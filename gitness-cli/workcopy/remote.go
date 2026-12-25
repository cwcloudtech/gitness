// Package workcopy is a scion client: a working copy of a scion repository, of gitness or of another
// server which speaks the same protocol: the one of https://github.com/CarterT27/scion.
package workcopy

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gitness-cli/scion"
	pb "gitness-cli/scion/scionpb"

	"github.com/klauspost/compress/zstd"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// Remote is a connection to a server.
type Remote struct {
	conn    *grpc.ClientConn
	objects pb.ObjectServiceClient
	query   pb.QueryServiceClient
	write   pb.WriteServiceClient
	// answered is set once the server has accepted a call.
	answered atomic.Bool
	// Cache has the objects which this machine already received. Nil: none.
	Cache *Cache
}

// SessionOver reports an error of a session which the server doesn't know anymore, before it did anything:
// the command can be run again with a new one.
func (r *Remote) SessionOver(err error) bool {
	return code(err, scion.Unauthenticated) && !r.answered.Load()
}

// Error is a refusal of the server, with its details.
type Error struct {
	Code, Message string
	Conflicts     *pb.ConflictReport
}

func (e *Error) Error() string {
	if e.Message == "" {
		return e.Code
	}
	return e.Message
}

func code(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}

func failure(err error, trailer metadata.MD) error {
	if err == nil {
		return nil
	}
	s, ok := status.FromError(err)
	if !ok {
		return err
	}
	out := &Error{Code: s.Code().String(), Message: s.Message()}
	if raw := trailer.Get("grpc-status-details-bin"); len(raw) > 0 {
		var d pb.ErrorDetail
		if proto.Unmarshal([]byte(raw[0]), &d) == nil && d.Code != "" {
			out.Code, out.Conflicts = d.Code, d.GetPayload().GetMergeConflict()
			if d.Message != "" {
				out.Message = d.Message
			}
		}
	}
	return out
}

type watched struct {
	grpc.ClientStream
	answered *atomic.Bool
}

func (w watched) RecvMsg(m any) error {
	err := w.ClientStream.RecvMsg(m)
	if err == nil {
		w.answered.Store(true)
	}
	if err == nil || errors.Is(err, io.EOF) {
		return err
	}
	return failure(err, w.Trailer())
}

// bearer signs the calls. The token never goes without TLS, but to this machine.
type bearer struct {
	token string
	local bool
}

func (b bearer) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{"authorization": "Bearer " + b.token}, nil
}
func (b bearer) RequireTransportSecurity() bool { return !b.local }

// patience is how long a server, or a proxy, has to answer.
const patience = 15 * time.Second

// reach waits for the connection before a call: by itself, gRPC goes on trying without an end when
// the name of a proxy is unknown.
func reach(ctx context.Context, c *grpc.ClientConn, server *url.URL) error {
	if c.GetState() == connectivity.Ready {
		return nil
	}
	through := ""
	if proxy, err := http.ProxyFromEnvironment(&http.Request{URL: server}); err == nil && proxy != nil {
		through = fmt.Sprintf(". It goes through the proxy %s of the environment: if it isn't needed, unset HTTPS_PROXY or add %s to NO_PROXY", proxy.Host, server.Hostname())
		look, end := context.WithTimeout(ctx, patience)
		defer end()
		if _, err := net.DefaultResolver.LookupHost(look, proxy.Hostname()); err != nil && ctx.Err() == nil {
			return fmt.Errorf("can't reach %s, the name of the proxy is unknown%s", server.Host, through)
		}
	}
	wait, end := context.WithTimeout(ctx, patience)
	defer end()
	c.Connect()
	for {
		switch state := c.GetState(); state {
		case connectivity.Ready:
			return nil
		case connectivity.TransientFailure:
			return nil // the call says why
		default:
			if !c.WaitForStateChange(wait, state) {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return fmt.Errorf("can't reach %s in %s%s", server.Host, patience, through)
			}
		}
	}
}

// Dial opens a connection. The address is https://host[:port], or http:// on this machine.
func Dial(endpoint, token string) (*Remote, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || strings.Trim(u.Path, "/") != "" || u.Scheme != "https" && u.Scheme != "http" {
		return nil, fmt.Errorf("the address of a scion server is https://host[:port], not %q", endpoint)
	}
	port, local := u.Port(), u.Scheme == "http"
	if local && !slices.Contains([]string{"localhost", "127.0.0.1", "::1"}, u.Hostname()) {
		return nil, fmt.Errorf("%s isn't https: a scion client needs it", endpoint)
	}
	how := insecure.NewCredentials()
	if !local {
		conf := &tls.Config{MinVersion: tls.VersionTLS12}
		if file := os.Getenv("SCION_CA_FILE"); file != "" {
			pem, err := os.ReadFile(file)
			if err != nil {
				return nil, err
			}
			conf.RootCAs = x509.NewCertPool()
			if !conf.RootCAs.AppendCertsFromPEM(pem) {
				return nil, fmt.Errorf("no certificate in %s", file)
			}
		}
		how = credentials.NewTLS(conf)
	}
	if port == "" {
		port = map[bool]string{true: "80", false: "443"}[local]
	}
	r := &Remote{}
	unary := func(ctx context.Context, method string, in, out any, c *grpc.ClientConn, next grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		if err := reach(ctx, c, u); err != nil {
			return err
		}
		var trailer metadata.MD
		err := next(ctx, method, in, out, c, append(opts, grpc.Trailer(&trailer))...)
		if err == nil {
			r.answered.Store(true)
		}
		return failure(err, trailer)
	}
	stream := func(ctx context.Context, desc *grpc.StreamDesc, c *grpc.ClientConn, method string, next grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
		if err := reach(ctx, c, u); err != nil {
			return nil, err
		}
		s, err := next(ctx, desc, c, method, opts...)
		if err != nil {
			return nil, failure(err, nil)
		}
		return watched{s, &r.answered}, nil
	}
	opts := []grpc.DialOption{grpc.WithTransportCredentials(how), grpc.WithUnaryInterceptor(unary), grpc.WithStreamInterceptor(stream),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(math.MaxInt32), grpc.MaxCallSendMsgSize(math.MaxInt32))}
	if token != "" {
		opts = append(opts, grpc.WithPerRPCCredentials(bearer{token, local}))
	}
	conn, err := grpc.NewClient(u.Hostname()+":"+port, opts...)
	if strings.Contains(u.Hostname(), ":") {
		conn, err = grpc.NewClient("["+u.Hostname()+"]:"+port, opts...)
	}
	if err != nil {
		return nil, err
	}
	r.conn, r.objects, r.query, r.write = conn, pb.NewObjectServiceClient(conn), pb.NewQueryServiceClient(conn), pb.NewWriteServiceClient(conn)
	return r, nil
}

// Close ends the connection.
func (r *Remote) Close() {
	if r.Cache != nil {
		r.Cache.close()
	}
	_ = r.conn.Close()
}

// Login changes the name and the secret of a service for a session, on a server which isn't gitness.
func (r *Remote) Login(ctx context.Context, name, secret string) (token string, expires time.Time, err error) {
	out, err := pb.NewAuthServiceClient(r.conn).Login(ctx, &pb.LoginRequest{Credential: &pb.LoginRequest_Service{Service: &pb.ServiceCredential{ServiceName: name, ServiceSecret: secret}}})
	if err != nil {
		return "", expires, err
	}
	return out.Token, time.Unix(out.ExpiresAtUnix, 0), nil
}

// Resolve finds a revision: a branch, a changeset or the beginning of its id, main@3, git:<sha>, main~2.
func (r *Remote) Resolve(ctx context.Context, revision string) (scion.ID, error) {
	out, err := r.query.Resolve(ctx, &pb.ResolveRequest{Revision: revision})
	if err != nil {
		return scion.ID{}, err
	}
	return scion.ParseID(out.Changeset)
}

// Objects reads objects, from the cache of this machine then from the server, each checked against its id. It
// gives them one by one, in any order.
func (r *Remote) Objects(ctx context.Context, ids []scion.ID, each func(scion.ID, []byte) error) error {
	unzip, err := zstd.NewReader(nil, zstd.WithDecoderMaxMemory(2*scion.MaxBlob))
	if err != nil {
		return err
	}
	defer unzip.Close()
	seen := make(map[scion.ID]bool, len(ids))
	ids = slices.DeleteFunc(slices.Clone(ids), func(id scion.ID) bool {
		had := seen[id]
		seen[id] = true
		return had
	})
	if r.Cache != nil {
		if ids, err = r.Cache.read(ctx, ids, unzip, each); err != nil || len(ids) == 0 {
			return err
		}
		if len(ids) >= together {
			done := r.Cache.first(ctx, ids)
			defer done()
			if ids, err = r.Cache.read(ctx, ids, unzip, each); err != nil || len(ids) == 0 {
				return err
			}
			defer r.Cache.publish() // before the next client
		}
	}
	var mu sync.Mutex
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(streams)
	for part := range slices.Chunk(ids, 1000) {
		g.Go(func() error {
			return r.some(ctx, part, unzip, func(id scion.ID, data []byte) error {
				mu.Lock()
				defer mu.Unlock()
				return each(id, data)
			})
		})
	}
	return g.Wait()
}

// streams is how many parts of the files come at the same time.
const streams = 4

func (r *Remote) some(ctx context.Context, ids []scion.ID, unzip *zstd.Decoder, each func(scion.ID, []byte) error) error {
	in := &pb.GetObjectsRequest{}
	for _, id := range ids {
		in.Ids = append(in.Ids, id[:])
	}
	s, err := r.objects.GetObjects(ctx, in)
	if err != nil {
		return err
	}
	open, count := map[scion.ID][]byte{}, 0
	for {
		c, err := s.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		id, err := scion.ParseID(c.Id)
		if err != nil {
			return err
		}
		if c.Status != pb.ItemStatus_OK {
			return fmt.Errorf("the server doesn't give the object %s: %s", id.Short(), strings.ToLower(c.Status.String()))
		}
		open[id] = append(open[id], c.Data...)
		if !c.Final {
			continue
		}
		data := open[id]
		sent := data
		delete(open, id)
		if c.Encoding == pb.Encoding_ZSTD {
			if data, err = unzip.DecodeAll(data, nil); err != nil {
				return err
			}
		}
		if scion.HashID(id.Kind(), data) != id {
			return fmt.Errorf("the object %s is damaged", id.Short())
		}
		if r.Cache != nil {
			r.Cache.keep(id, data, sent, c.Encoding == pb.Encoding_ZSTD)
		}
		count++
		if err := each(id, data); err != nil {
			return err
		}
	}
	if count != len(ids) {
		return errors.New("the server didn't send every object")
	}
	return nil
}

func (r *Remote) blob(ctx context.Context, i *scion.Info) (data []byte, err error) {
	if i == nil {
		return nil, nil
	}
	err = r.Objects(ctx, []scion.ID{i.ID}, func(_ scion.ID, b []byte) error { data = b; return nil })
	return data, err
}

// Changeset reads a changeset.
func (r *Remote) Changeset(ctx context.Context, id scion.ID) (*scion.Changeset, error) {
	out, err := r.query.GetChangesets(ctx, &pb.GetChangesetsRequest{Ids: [][]byte{id[:]}})
	if err != nil {
		return nil, err
	}
	if len(out.Items) != 1 || out.Items[0].Status != pb.ItemStatus_OK || out.Items[0].GetEncoded() == nil {
		return nil, fmt.Errorf("the server doesn't give the whole changeset %s", id.Short())
	}
	b := out.Items[0].GetEncoded()
	if scion.HashID(scion.ChangesetKind, b) != id {
		return nil, fmt.Errorf("the changeset %s is damaged", id.Short())
	}
	return scion.DecodeChangeset(b)
}

// Files lists the files of a tree, or the ones a working copy with only some folders has. The trees of
// the others aren't read, nor the ones which are here already.
func (r *Remote) Files(ctx context.Context, root scion.ID, folders []string, here map[scion.ID]folder) (map[string]scion.Info, error) {
	out := map[string]scion.Info{}
	level := map[scion.ID][]string{root: {""}} // a same tree can be at several places
	for len(level) > 0 {
		var ids []scion.ID
		for id := range level {
			if id != scion.EmptyTree {
				ids = append(ids, id)
			}
		}
		// What the working copy has isn't asked again.
		ids = slices.DeleteFunc(ids, func(id scion.ID) bool {
			f, ok := here[id]
			for _, dir := range level[id] {
				if !ok {
					break
				}
				f.each("", func(p string, i scion.Info) {
					if opened(path.Dir(dir+p), folders) {
						out[dir+p] = i
					}
				})
			}
			return ok
		})
		next := map[scion.ID][]string{}
		if err := r.Objects(ctx, ids, func(id scion.ID, data []byte) error {
			t, err := scion.DecodeTree(data)
			if err != nil {
				return err
			}
			for _, dir := range level[id] {
				for _, e := range t.Entries {
					path := dir + e.Name
					if err := safe(path); err != nil {
						return err
					}
					if e.Mode == scion.Dir {
						if !opened(path, folders) {
							continue
						}
						next[e.ID] = append(next[e.ID], path+"/")
					} else {
						out[path] = e.Info
					}
				}
			}
			return nil
		}); err != nil {
			return nil, err
		}
		level = next
	}
	return out, nil
}

// upload sends the files the server doesn't have. read gives the content of a file.
func (r *Remote) upload(ctx context.Context, files []scion.ID, read func(scion.ID) ([]byte, error)) (int, error) {
	slices.SortFunc(files, func(a, b scion.ID) int { return slices.Compare(a[:], b[:]) })
	files = slices.Compact(files)
	var missing []scion.ID
	for part := range slices.Chunk(files, 1000) {
		in := &pb.HasObjectsRequest{}
		for _, id := range part {
			in.Ids = append(in.Ids, id[:])
		}
		out, err := r.objects.HasObjects(ctx, in)
		if err != nil {
			return 0, err
		}
		for i, ok := range out.Present {
			if !ok && i < len(part) {
				missing = append(missing, part[i])
			}
		}
	}
	if len(missing) == 0 {
		return 0, nil
	}
	s, err := r.write.UploadObjects(ctx)
	if err != nil {
		return 0, err
	}
	for _, id := range missing {
		data, err := read(id)
		if err != nil {
			return 0, err
		}
		if scion.HashID(scion.Blob, data) != id {
			return 0, errors.New("a file changed while it was sent: start again")
		}
		if err := s.Send(&pb.UploadItem{Id: id[:], Kind: uint32(scion.Blob), Data: data}); err != nil {
			break // the reason comes with the answer
		}
	}
	out, err := s.CloseAndRecv()
	if err != nil {
		return 0, err
	}
	for _, x := range out.Results {
		if x.Status != pb.ItemStatus_OK {
			return 0, &Error{Code: x.ErrorCode, Message: x.Message}
		}
	}
	return len(missing), nil
}

// Entry is a changeset of a history.
type Entry struct {
	ID       string    `json:"id"`
	ChangeID string    `json:"change_id"`
	Parents  []string  `json:"parents"`
	Author   string    `json:"author"`
	Date     time.Time `json:"date"`
	Message  string    `json:"message"`
	author   scion.Meta
	change   scion.ChangeID
}

// Log lists a history, the latest first.
func (r *Remote) Log(ctx context.Context, from scion.ID, path string, limit uint32) ([]Entry, error) {
	in := &pb.LogRequest{From: from[:], Limit: limit}
	if path != "" {
		in.Path = []byte(path)
	}
	res, err := r.query.Log(ctx, in)
	if err != nil {
		return nil, err
	}
	out := []Entry{}
	for _, e := range res.Entries {
		id, err := scion.ParseID(e.Id)
		if err != nil {
			return nil, err
		}
		x := Entry{ID: id.String(), Parents: []string{}, Author: "<redacted>"}
		if c, err := scion.DecodeChangeset(e.Changeset.GetEncoded()); err == nil {
			x.change, x.ChangeID = c.Change, c.Change.String()
			for _, p := range c.Parents {
				x.Parents = append(x.Parents, p.String())
			}
		}
		if m := e.Meta; m != nil && !m.Redacted {
			x.Author, x.Message = string(m.Author), string(m.Message)
			x.author = scion.Meta{Author: m.Author, AuthorTime: scion.Time{Seconds: m.AuthorTime.GetSeconds(), Zone: m.AuthorTime.GetTzOffsetMinutes()}, Message: m.Message}
			x.Date = time.Unix(x.author.AuthorTime.Seconds, 0).In(time.FixedZone("", int(x.author.AuthorTime.Zone)*60))
		}
		out = append(out, x)
	}
	return out, nil
}

func (r *Remote) entry(ctx context.Context, id scion.ID) (*Entry, error) {
	l, err := r.Log(ctx, id, "", 1)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 {
		return nil, fmt.Errorf("no changeset %s", id.Short())
	}
	return &l[0], nil
}

func (r *Remote) create(ctx context.Context, parents []scion.ID, delta []scion.Change, m scion.Meta, change scion.ChangeID) (id scion.ID, err error) {
	in := &pb.CreateChangesetRequest{ChangeId: change[:], MetaFields: &pb.MetaFields{Author: m.Author, AuthorTime: &pb.Timestamp{Seconds: m.AuthorTime.Seconds, TzOffsetMinutes: m.AuthorTime.Zone}, Message: m.Message}}
	for _, p := range parents {
		in.Parents = append(in.Parents, p[:])
	}
	for _, d := range delta {
		e := &pb.DeltaEntryMsg{Path: []byte(d.Path), Op: 2}
		if d.File != nil {
			e.Op, e.Mode, e.Id, e.Size = 1, uint32(d.File.Mode), d.File.ID[:], d.File.Size
		}
		in.Delta = append(in.Delta, e)
	}
	out, err := r.write.CreateChangeset(ctx, in)
	if err != nil {
		return id, err
	}
	return scion.ParseID(out.ChangesetId)
}

// Patch is the difference of a file.
type Patch struct {
	Path     string `json:"path"`
	Old, New *scion.Info
	Text     string `json:"text"`
}

// Compare gives the differences between two changesets. Without the first one, all the files are new.
func (r *Remote) Compare(ctx context.Context, a, b scion.ID) ([]Patch, error) {
	in := &pb.DiffRequest{B: b[:], IncludeContentHunks: true}
	if !a.IsZero() {
		in.A = a[:]
	}
	s, err := r.query.Diff(ctx, in)
	if err != nil {
		return nil, err
	}
	var out []Patch
	for {
		m, err := s.Recv()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		var hunks []scion.Hunk
		for _, h := range m.Hunks {
			hunks = append(hunks, scion.Hunk{OldStart: h.OldStart, OldLines: h.OldLines, NewStart: h.NewStart, NewLines: h.NewLines, Lines: h.Lines})
		}
		p := Patch{Path: string(m.Path), Old: info(m.OldEntry), New: info(m.NewEntry)}
		p.Text = patch(p, hunks, m.Binary)
		out = append(out, p)
	}
}

func info(e *pb.EntryInfo) *scion.Info {
	if e == nil {
		return nil
	}
	id, err := scion.ParseID(e.Id)
	if err != nil {
		return nil
	}
	return &scion.Info{Mode: scion.Mode(e.Mode), ID: id, Size: e.Size} // #nosec G115 -- 1 to 4
}

// Line is a line of a file with the changeset which brought it.
type Line struct {
	Changeset string `json:"changeset"`
	Number    int    `json:"number"`
	Text      string `json:"text"`
}

// Blame tells which changeset brought each line of a file.
func (r *Remote) Blame(ctx context.Context, at scion.ID, path string) ([]Line, error) {
	res, err := r.query.Blame(ctx, &pb.BlameRequest{Changeset: at[:], Path: []byte(path)})
	if err != nil {
		return nil, err
	}
	data, err := r.Cat(ctx, at, path)
	if err != nil {
		return nil, err
	}
	lines, out := strings.SplitAfter(string(data), "\n"), []Line{}
	for _, x := range res.Ranges {
		id, err := scion.ParseID(x.OriginChangeset)
		if err != nil {
			return nil, err
		}
		for i := int(x.StartLine); i < int(x.StartLine)+int(x.LineCount) && i < len(lines); i++ {
			out = append(out, Line{id.String(), i + 1, strings.TrimRight(lines[i], "\r\n")})
		}
	}
	slices.SortFunc(out, func(a, b Line) int { return a.Number - b.Number })
	return out, nil
}

// Cat reads a file at a revision.
func (r *Remote) Cat(ctx context.Context, at scion.ID, path string) ([]byte, error) {
	s, err := r.query.ReadPath(ctx, &pb.ReadPathRequest{Changeset: at[:], Path: []byte(path)})
	if err != nil {
		return nil, err
	}
	var out []byte
	for {
		c, err := s.Recv()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		out = append(out, c.Data...)
	}
}
