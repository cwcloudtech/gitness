// Package scionclient sends a change to a scion repository, of gitness or of another server which speaks the
// same protocol: the one of https://github.com/CarterT27/scion.
package scionclient

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"gitness-api/internal/scion"
	pb "gitness-api/internal/scion/scionpb"
)

const patience = 30 * time.Second

// Client is a connection to a server.
type Client struct {
	conn    *grpc.ClientConn
	objects pb.ObjectServiceClient
	query   pb.QueryServiceClient
	write   pb.WriteServiceClient
}

// Error is a refusal of the server.
type Error struct{ Code, Message string }

func (e *Error) Error() string {
	if e.Message == "" {
		return e.Code
	}
	return e.Message
}

// Is tells the code of a refusal.
func Is(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}

func failure(err error, trailer metadata.MD) error {
	s, ok := status.FromError(err)
	if err == nil || !ok {
		return err
	}
	out := &Error{Code: s.Code().String(), Message: s.Message()}
	if raw := trailer.Get("grpc-status-details-bin"); len(raw) > 0 {
		var d pb.ErrorDetail
		if proto.Unmarshal([]byte(raw[0]), &d) == nil && d.Code != "" {
			out.Code = d.Code
			if d.Message != "" {
				out.Message = d.Message
			}
		}
	}
	return out
}

type stream struct{ grpc.ClientStream }

func (s stream) RecvMsg(m any) error {
	err := s.ClientStream.RecvMsg(m)
	if err == nil || errors.Is(err, io.EOF) {
		return err
	}
	return failure(err, s.Trailer())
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

// Dial opens a connection to https://host[:port], or http:// on this machine. A login doesn't have a token yet.
func Dial(endpoint, token string, dial func(ctx context.Context, network, address string) (net.Conn, error)) (*Client, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || strings.Trim(u.Path, "/") != "" || u.Scheme != "https" && u.Scheme != "http" {
		return nil, fmt.Errorf("the address of a scion server is https://host[:port], not %q", endpoint)
	}
	port, local := u.Port(), u.Scheme == "http"
	if local && !slices.Contains([]string{"localhost", "127.0.0.1", "::1"}, u.Hostname()) {
		return nil, fmt.Errorf("%s isn't https: scion needs it", endpoint)
	}
	how := credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12})
	if local {
		how = insecure.NewCredentials()
	}
	if port == "" {
		port = map[bool]string{true: "80", false: "443"}[local]
	}
	opts := []grpc.DialOption{grpc.WithTransportCredentials(how),
		grpc.WithContextDialer(func(ctx context.Context, address string) (net.Conn, error) { return dial(ctx, "tcp", address) }),
		grpc.WithUnaryInterceptor(func(ctx context.Context, method string, in, out any, c *grpc.ClientConn, next grpc.UnaryInvoker, opts ...grpc.CallOption) error {
			var trailer metadata.MD
			return failure(next(ctx, method, in, out, c, append(opts, grpc.Trailer(&trailer))...), trailer)
		}),
		grpc.WithStreamInterceptor(func(ctx context.Context, desc *grpc.StreamDesc, c *grpc.ClientConn, method string, next grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
			s, err := next(ctx, desc, c, method, opts...)
			if err != nil {
				return nil, failure(err, nil)
			}
			return stream{s}, nil
		}),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(math.MaxInt32), grpc.MaxCallSendMsgSize(math.MaxInt32))}
	if token != "" {
		opts = append(opts, grpc.WithPerRPCCredentials(bearer{token, local}))
	}
	// passthrough: the names are resolved by dial, which refuses the local network.
	conn, err := grpc.NewClient("passthrough:///"+net.JoinHostPort(u.Hostname(), port), opts...)
	if err != nil {
		return nil, err
	}
	return &Client{conn, pb.NewObjectServiceClient(conn), pb.NewQueryServiceClient(conn), pb.NewWriteServiceClient(conn)}, nil
}

// Close ends the connection.
func (c *Client) Close() { _ = c.conn.Close() }

// Login changes the name and the secret of a service for the token of a session.
func (c *Client) Login(ctx context.Context, name, secret string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	out, err := pb.NewAuthServiceClient(c.conn).Login(ctx, &pb.LoginRequest{Credential: &pb.LoginRequest_Service{Service: &pb.ServiceCredential{ServiceName: name, ServiceSecret: secret}}})
	return out.GetToken(), err
}

// Tip is the last changeset of a branch, with its files.
func (c *Client) Tip(ctx context.Context, branch string) (id scion.ID, files map[string]scion.Info, err error) {
	out, err := c.query.Resolve(ctx, &pb.ResolveRequest{Revision: branch})
	if err != nil {
		return id, nil, err
	}
	if id, err = scion.ParseID(out.Changeset); err != nil {
		return id, nil, err
	}
	got, err := c.query.GetChangesets(ctx, &pb.GetChangesetsRequest{Ids: [][]byte{id[:]}})
	if err != nil {
		return id, nil, err
	}
	if len(got.Items) != 1 || got.Items[0].Status != pb.ItemStatus_OK || got.Items[0].GetEncoded() == nil {
		return id, nil, fmt.Errorf("the server doesn't give the whole changeset %s", id.Short())
	}
	raw := got.Items[0].GetEncoded()
	if scion.HashID(scion.ChangesetKind, raw) != id {
		return id, nil, fmt.Errorf("the changeset %s is damaged", id.Short())
	}
	x, err := scion.DecodeChangeset(raw)
	if err != nil {
		return id, nil, err
	}
	files, err = c.files(ctx, x.Root)
	return id, files, err
}

func (c *Client) files(ctx context.Context, root scion.ID) (map[string]scion.Info, error) {
	out := map[string]scion.Info{}
	level := map[scion.ID][]string{root: {""}} // a same tree can be at several places
	for len(level) > 0 {
		var ids []scion.ID
		for id := range level {
			if id != scion.EmptyTree {
				ids = append(ids, id)
			}
		}
		next := map[scion.ID][]string{}
		if err := c.read(ctx, ids, func(id scion.ID, data []byte) error {
			t, err := scion.DecodeTree(data)
			if err != nil {
				return err
			}
			for _, dir := range level[id] {
				for _, e := range t.Entries {
					if e.Mode == scion.Dir {
						next[e.ID] = append(next[e.ID], dir+e.Name+"/")
					} else {
						out[dir+e.Name] = e.Info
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

// Blob reads the content of a file.
func (c *Client) Blob(ctx context.Context, id scion.ID) (data []byte, err error) {
	err = c.read(ctx, []scion.ID{id}, func(_ scion.ID, b []byte) error { data = b; return nil })
	return data, err
}

// read gives objects one by one, each checked against its id.
func (c *Client) read(ctx context.Context, ids []scion.ID, each func(scion.ID, []byte) error) error {
	unzip, err := zstd.NewReader(nil, zstd.WithDecoderMaxMemory(2*scion.MaxBlob))
	if err != nil {
		return err
	}
	defer unzip.Close()
	for part := range slices.Chunk(ids, 1000) {
		in := &pb.GetObjectsRequest{}
		for _, id := range part {
			in.Ids = append(in.Ids, id[:])
		}
		s, err := c.objects.GetObjects(ctx, in)
		if err != nil {
			return err
		}
		open, count := map[scion.ID][]byte{}, 0
		for {
			x, err := s.Recv()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return err
			}
			id, err := scion.ParseID(x.Id)
			if err != nil {
				return err
			}
			if x.Status != pb.ItemStatus_OK {
				return fmt.Errorf("the server doesn't give the object %s: %s", id.Short(), strings.ToLower(x.Status.String()))
			}
			if open[id] = append(open[id], x.Data...); len(open[id]) > 2*scion.MaxBlob {
				return fmt.Errorf("the object %s is too big", id.Short())
			}
			if !x.Final {
				continue
			}
			data := open[id]
			delete(open, id)
			if x.Encoding == pb.Encoding_ZSTD {
				if data, err = unzip.DecodeAll(data, nil); err != nil {
					return err
				}
			}
			if scion.HashID(id.Kind(), data) != id {
				return fmt.Errorf("the object %s is damaged", id.Short())
			}
			count++
			if err := each(id, data); err != nil {
				return err
			}
		}
		if count != len(part) {
			return errors.New("the server didn't send every object")
		}
	}
	return nil
}

// File is a file to write in a change.
type File struct {
	Path       string
	Content    []byte
	Executable bool
}

func (f File) info() scion.Info {
	i := scion.Info{Mode: scion.File, ID: scion.HashID(scion.Blob, f.Content), Size: uint64(len(f.Content))}
	if f.Executable {
		i.Mode = scion.Executable
	}
	return i
}

// Send makes a changeset with files on top of another one, whose files are known. It's on no branch yet.
// ok is false when nothing changes.
func (c *Client) Send(ctx context.Context, parent scion.ID, known map[string]scion.Info, files []File, author, message string) (id scion.ID, ok bool, err error) {
	files = slices.DeleteFunc(slices.Clone(files), func(f File) bool {
		i, old := f.info(), known[f.Path]
		return scion.Same(&i, &old)
	})
	if len(files) == 0 {
		return id, false, nil
	}
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	s, err := c.write.UploadObjects(ctx)
	if err != nil {
		return id, false, err
	}
	sent := map[scion.ID]bool{}
	for _, f := range files {
		i := f.info()
		if sent[i.ID] {
			continue
		}
		sent[i.ID] = true
		if s.Send(&pb.UploadItem{Id: i.ID[:], Kind: uint32(scion.Blob), Data: f.Content}) != nil {
			break // the reason comes with the answer
		}
	}
	up, err := s.CloseAndRecv()
	if err != nil {
		return id, false, err
	}
	for _, x := range up.Results {
		if x.Status != pb.ItemStatus_OK {
			return id, false, &Error{x.ErrorCode, x.Message}
		}
	}
	var change scion.ChangeID
	if _, err := rand.Read(change[:]); err != nil {
		return id, false, err
	}
	in := &pb.CreateChangesetRequest{ChangeId: change[:], Parents: [][]byte{parent[:]},
		MetaFields: &pb.MetaFields{Author: []byte(author), AuthorTime: &pb.Timestamp{Seconds: time.Now().Unix()}, Message: []byte(message)}}
	for _, f := range files {
		i := f.info()
		in.Delta = append(in.Delta, &pb.DeltaEntryMsg{Path: []byte(f.Path), Op: 1, Mode: uint32(i.Mode), Id: i.ID[:], Size: i.Size})
	}
	out, err := c.write.CreateChangeset(ctx, in)
	if err != nil {
		return id, false, err
	}
	id, err = scion.ParseID(out.ChangesetId)
	return id, err == nil, err
}

// Land puts a changeset on a branch, and gives the one it became there.
func (c *Client) Land(ctx context.Context, branch string, id scion.ID) (scion.ID, error) {
	out, err := c.write.Land(ctx, &pb.LandRequest{Ref: branch, Head: id[:]})
	if err != nil {
		return scion.ID{}, err
	}
	return scion.ParseID(out.Target)
}
