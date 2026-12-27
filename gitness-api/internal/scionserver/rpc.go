package scionserver

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"gitness-api/internal/core"
	"gitness-api/internal/gitn"
	"gitness-api/internal/scion"
	pb "gitness-api/internal/scion/scionpb"
)

// rpc answers the scion.v1 protocol. A session gives the project: the calls don't name it.
type rpc struct {
	s *Store
	pb.UnimplementedObjectServiceServer
	pb.UnimplementedQueryServiceServer
	pb.UnimplementedWriteServiceServer
	pb.UnimplementedRefServiceServer
	pb.UnimplementedAuthServiceServer
	pb.UnimplementedAdminServiceServer
}

// Handler serves the calls, on the port of the API.
func (s *Store) Handler() http.Handler {
	x := &rpc{s: s}
	g := grpc.NewServer(grpc.UnaryInterceptor(x.unary), grpc.StreamInterceptor(x.stream), grpc.MaxRecvMsgSize(scion.MaxBlob+1<<20), grpc.MaxSendMsgSize(math.MaxInt32))
	pb.RegisterObjectServiceServer(g, x)
	pb.RegisterQueryServiceServer(g, x)
	pb.RegisterWriteServiceServer(g, x)
	pb.RegisterRefServiceServer(g, x)
	pb.RegisterAuthServiceServer(g, x)
	pb.RegisterAdminServiceServer(g, x)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/grpc") {
			http.Error(w, "The scion protocol is gRPC, over HTTP/2.", http.StatusUnsupportedMediaType)
			return
		}
		// Most of the calls read: only the ones which write are audited.
		if name := r.URL.Path[strings.LastIndexByte(r.URL.Path, '/')+1:]; slices.Contains(audited, name) {
			core.TrailOf(r.Context()).Action = "scion " + name
		}
		g.ServeHTTP(flushed{w}, r)
	})
}

var audited = []string{"CreateChangeset", "Rebase", "Merge", "Land", "UpdateRef", "CreateRef", "DeleteRef", "Login"}

// flushed gives gRPC the flush of the writer below the ones of the middleware.
type flushed struct{ http.ResponseWriter }

func (f flushed) Flush() { _ = http.NewResponseController(f.ResponseWriter).Flush() }

type sessionKey struct{}

// public are the calls a client makes before it signs in.
func public(method string) bool {
	return strings.HasSuffix(method, "/GetServerInfo") || strings.HasSuffix(method, "/Login")
}

func (x *rpc) enter(ctx context.Context, method string) (context.Context, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	kind, token, _ := strings.Cut(strings.Join(md.Get("authorization"), ""), " ")
	if !strings.EqualFold(kind, "bearer") || token == "" {
		if public(method) {
			return ctx, nil
		}
		return ctx, scion.Errorf(scion.Unauthenticated, "missing bearer token")
	}
	c, err := x.s.session(ctx, token)
	if err != nil {
		if public(method) && errors.Is(err, errSession) {
			return ctx, nil
		}
		return ctx, err
	}
	tr := core.TrailOf(ctx)
	tr.User, tr.Via, tr.Token, tr.Known, tr.Target = c.By.User, "scion", c.With, true, c.Project.FullPath
	return context.WithValue(ctx, sessionKey{}, c), nil
}

var trailer = metadata.Pairs("scion-policy-epoch", "0", "scion-redaction-epoch", "0", "scion-tier", "server")

func (x *rpc) unary(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (out any, err error) {
	defer x.recovered(ctx, info.FullMethod, &err)
	_ = grpc.SetTrailer(ctx, trailer)
	if ctx, err = x.enter(ctx, info.FullMethod); err == nil {
		out, err = next(ctx, req)
	}
	if err != nil {
		detail, st := x.failure(ctx, info.FullMethod, err)
		_ = grpc.SetTrailer(ctx, detail)
		return nil, st
	}
	return out, nil
}

type session struct {
	grpc.ServerStream
	ctx context.Context
}

func (s session) Context() context.Context { return s.ctx }

func (x *rpc) stream(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, next grpc.StreamHandler) (err error) {
	defer x.recovered(ss.Context(), info.FullMethod, &err)
	ss.SetTrailer(trailer)
	ctx, err := x.enter(ss.Context(), info.FullMethod)
	if err == nil {
		err = next(srv, session{ss, ctx})
	}
	if err != nil {
		detail, st := x.failure(ctx, info.FullMethod, err)
		ss.SetTrailer(detail)
		return st
	}
	return nil
}

func (x *rpc) recovered(ctx context.Context, method string, err *error) {
	if v := recover(); v != nil {
		slog.Error("scion call panicked", "method", method, "cid", core.TrailOf(ctx).CID, "panic", v)
		*err = status.Error(codes.Internal, "internal error, CID: "+core.TrailOf(ctx).CID)
	}
}

var statuses = map[string]codes.Code{
	scion.NotFound: codes.NotFound, scion.PermissionDenied: codes.PermissionDenied, scion.Unauthenticated: codes.Unauthenticated,
	scion.InvalidArgument: codes.InvalidArgument, scion.TooLarge: codes.InvalidArgument, scion.Integrity: codes.DataLoss,
	scion.MergeConflict: codes.Aborted, scion.RefVersionMismatch: codes.Aborted, scion.AlreadyLanded: codes.AlreadyExists,
	scion.AmbiguousMergeBase: codes.FailedPrecondition, scion.NotFastForward: codes.FailedPrecondition, scion.EmptyChange: codes.FailedPrecondition,
	scion.Unavailable: codes.Unavailable,
}

// failure is the status of an error, and its details. An unknown one only gives its number.
func (x *rpc) failure(ctx context.Context, method string, err error) (metadata.MD, error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return nil, status.FromContextError(err).Err()
	}
	if _, ok := status.FromError(err); ok {
		return nil, err
	}
	var e *scion.Error
	var refused core.InputError
	switch {
	case errors.As(err, &e):
	case errors.As(err, &refused):
		e = scion.Errorf(scion.PermissionDenied, "%s", string(refused))
	default:
		cid := core.TrailOf(ctx).CID
		slog.Error("scion call failed", "method", method, "cid", cid, "error", err)
		return nil, status.Error(codes.Internal, "internal error, CID: "+cid)
	}
	detail, _ := proto.Marshal(&pb.ErrorDetail{Code: e.Code, Message: e.Message, Retryable: e.Code == scion.Unavailable || e.Code == scion.RefVersionMismatch, Payload: payload(e)})
	return metadata.Pairs("grpc-status-details-bin", string(detail)), status.Error(statuses[e.Code], e.Message)
}

func payload(e *scion.Error) *pb.ErrorPayload {
	switch p := e.Payload.(type) {
	case scion.Subcode:
		return &pb.ErrorPayload{Kind: &pb.ErrorPayload_Subcode{Subcode: string(p)}}
	case scion.Limit:
		return &pb.ErrorPayload{Kind: &pb.ErrorPayload_Limit{Limit: &pb.LimitPayload{Name: p.Name, Limit: p.Limit, Actual: p.Actual}}}
	case scion.RefState:
		return &pb.ErrorPayload{Kind: &pb.ErrorPayload_RefMismatch{RefMismatch: &pb.RefMismatch{CurrentVersion: p.Version, CurrentTarget: p.Target[:]}}}
	case scion.Landed:
		return &pb.ErrorPayload{Kind: &pb.ErrorPayload_AlreadyLanded{AlreadyLanded: &pb.AlreadyLandedPayload{Source: p.Source[:], Result: p.Result[:], Version: p.Version}}}
	case []scion.ID:
		return &pb.ErrorPayload{Kind: &pb.ErrorPayload_Candidates{Candidates: &pb.Candidates{Ids: raw(p)}}}
	case *scion.Report:
		out := &pb.ConflictReport{}
		for _, c := range p.Clean {
			out.CleanEntries = append(out.CleanEntries, &pb.CleanEntry{Path: []byte(c.Path), Entry: entry(c.File)})
		}
		for _, c := range p.Conflicts {
			m := &pb.ConflictMsg{Path: []byte(c.Path), Kind: c.Kind, Base: entry(c.Base), Ours: entry(c.Ours), Theirs: entry(c.Theirs)}
			for _, h := range c.Regions {
				m.Hunks = append(m.Hunks, &pb.ConflictHunk{BaseStart: h.BaseStart, BaseEnd: h.BaseEnd, OursStart: h.OursStart, OursEnd: h.OursEnd, TheirsStart: h.TheirsStart, TheirsEnd: h.TheirsEnd})
			}
			out.Conflicts = append(out.Conflicts, m)
		}
		return &pb.ErrorPayload{Kind: &pb.ErrorPayload_MergeConflict{MergeConflict: out}}
	}
	return nil
}

func entry(i *scion.Info) *pb.EntryInfo {
	if i == nil {
		return nil
	}
	return &pb.EntryInfo{Mode: uint32(i.Mode), Id: bytes.Clone(i.ID[:]), Size: i.Size}
}

func field(b []byte, name string) (scion.ID, error) {
	if len(b) == 0 {
		return scion.ID{}, scion.Invalid("missing_field", "%s is required", name)
	}
	id, err := scion.ParseID(b)
	var e *scion.Error
	if errors.As(err, &e) {
		e.Message = name + ": " + e.Message
	}
	return id, err
}

func fields(l [][]byte, name string) ([]scion.ID, error) {
	out := make([]scion.ID, len(l))
	for i, b := range l {
		id, err := field(b, name)
		if err != nil {
			return nil, err
		}
		out[i] = id
	}
	return out, nil
}

func ofKind(id scion.ID, k scion.Kind, name string) error {
	if id.Kind() != k {
		return scion.Invalid("invalid_kind", "%s has the wrong kind", name)
	}
	return nil
}

func (x *rpc) open(ctx context.Context) (*Session, *Repo) {
	c := ctx.Value(sessionKey{}).(*Session)
	return c, x.s.Open(c.Project, c.By)
}

// writer opens the repository for a change.
func (x *rpc) writer(ctx context.Context) (*Session, *Repo, error) {
	c, r := x.open(ctx)
	if !c.Write {
		return nil, nil, scion.Errorf(scion.PermissionDenied, "you can't write in %s: the role Developer is needed, and a token which has the scope api or write_repository", c.Project.FullPath)
	}
	if c.Project.Archived {
		return nil, nil, scion.Errorf(scion.PermissionDenied, "the project is archived: it's read-only")
	}
	if err := x.s.Writable(ctx, c.Project.ID); err == core.ErrConverting {
		return nil, nil, scion.Errorf(scion.PermissionDenied, "the repository is being converted: it's read-only until the end")
	} else if err != nil {
		return nil, nil, err
	}
	return c, r, nil
}

func (r *Repo) changeset(ctx context.Context, b []byte, name string) (*Set, error) {
	id, err := field(b, name)
	if err != nil {
		return nil, err
	}
	if err := ofKind(id, scion.ChangesetKind, name); err != nil {
		return nil, err
	}
	return r.Set(ctx, id)
}

// ---- objects

func (x *rpc) GetServerInfo(ctx context.Context, _ *pb.GetServerInfoRequest) (*pb.ServerInfo, error) {
	pub := x.s.key().Public().(ed25519.PublicKey)
	out := &pb.ServerInfo{ProtocolVersions: []string{"scion.v1"}, Repo: "gitness",
		TokenPublicKeys: []*pb.PublicKey{{Kid: keyID(pub), Ed25519: pub}},
		Limits:          &pb.LimitsMsg{MaxBlobBytes: scion.MaxBlob, MaxDeltaEntries: scion.MaxDelta, MaxParents: scion.MaxParents, MaxMessageBytes: scion.MaxMessage, MergeMaxTextBytes: scion.MaxText},
		GithubClientId:  "gitness", GithubOauthBaseUrl: x.s.Cfg.ExternalURL + "/v1/scion"}
	if c, ok := ctx.Value(sessionKey{}).(*Session); ok {
		out.Repo = c.Project.FullPath
	}
	return out, nil
}

const chunk = 1 << 20

// accessClass is the one of every object. ROOT would say that who reads one object of this server reads them
// all: a cache between it and its clients, as scion-daemon, would then give the files of a project to the
// members of another one. With this one, it asks CheckAccess for each reader.
const accessClass = pb.AccessClass_RESTRICTED

// content is an object as the protocol sends it. Without the data, only its size.
func (r *Repo) content(ctx context.Context, id scion.ID, data bool) ([]byte, uint64, error) {
	switch id.Kind() {
	case scion.Blob:
		if !data {
			err := r.load(ctx, id)
			o, ok := r.objects[id]
			if err == nil && !ok {
				err = missing("blob", id)
			}
			return nil, o.size, err
		}
		b, err := r.Blob(ctx, id)
		return b, uint64(len(b)), err
	case scion.ChangesetKind:
		s, err := r.Set(ctx, id)
		if err != nil {
			return nil, 0, err
		}
		return s.Encoded, uint64(len(s.Encoded)), nil
	}
	if id == scion.EmptyTree {
		b := (&scion.Tree{}).Encode()
		return b, uint64(len(b)), nil
	}
	err := r.load(ctx, id)
	b := r.objects[id].data
	if err == nil && b == nil {
		err = missing("object", id)
	}
	return b, uint64(len(b)), err
}

// prepare reads together what content will need, one id after the other. With whole, the files which are asked for
// from their start to their end are found in r.frames, as they are sent.
func (r *Repo) prepare(ctx context.Context, ids []scion.ID, data, whole bool) error {
	r.frames = nil
	var sets, objects []scion.ID
	for _, id := range ids {
		if id.Kind() == scion.ChangesetKind {
			sets = append(sets, id)
		} else {
			objects = append(objects, id)
		}
	}
	if _, err := r.Sets(ctx, sets...); err != nil {
		return err
	}
	if err := r.load(ctx, objects...); err != nil || !data {
		return err
	}
	whole = whole && r.s.Frames.usable()
	var blobs []scion.ID // the ones of the project
	for _, id := range objects {
		if _, ok := r.objects[id]; ok && id.Kind() == scion.Blob {
			blobs = append(blobs, id)
		}
	}
	if whole {
		r.frames = r.s.Frames.Get(blobs)
	}
	var shas []string
	var closed, known []scion.ID
	for _, id := range blobs {
		if _, ok := r.frames[id]; ok {
			continue
		}
		if o := r.objects[id]; o.data == nil {
			shas, closed = append(shas, o.sha), append(closed, id)
		} else {
			known = append(known, id)
		}
	}
	if err := r.ask(ctx, shas); err != nil {
		return err
	}
	if err := together(closed, func(id scion.ID) error {
		if o, ok := r.ahead[r.objects[id].sha]; ok {
			return intact(id, o.Data)
		}
		return nil
	}); err != nil {
		return err
	}
	for _, id := range closed {
		r.checked[id] = true
	}
	if !whole {
		return nil
	}
	fresh := make(map[scion.ID][]byte, len(closed)+len(known))
	for _, id := range closed {
		if o, ok := r.ahead[r.objects[id].sha]; ok {
			fresh[id] = o.Data
		}
	}
	for _, id := range known {
		fresh[id] = r.objects[id].data
	}
	r.s.Frames.Later(fresh)
	return nil
}

func isMissing(err error) bool {
	var e *scion.Error
	return errors.As(err, &e) && e.Code == scion.NotFound
}

func sendFrame(out grpc.ServerStreamingServer[pb.ObjectChunk], id scion.ID, f frame) error {
	encoding := pb.Encoding_RAW
	if f.zstd {
		encoding = pb.Encoding_ZSTD
	}
	for at := 0; at == 0 || at < len(f.data); at += chunk {
		end := min(at+chunk, len(f.data))
		if err := out.Send(&pb.ObjectChunk{Id: id[:], Status: pb.ItemStatus_OK, Encoding: encoding, TotalSize: f.size, AccessClass: accessClass,
			Offset: uint64(at), Data: f.data[at:end], Final: end == len(f.data)}); err != nil { // #nosec G115 -- not negative
			return err
		}
	}
	return nil
}

func (x *rpc) GetObjects(in *pb.GetObjectsRequest, out grpc.ServerStreamingServer[pb.ObjectChunk]) error {
	ctx := out.Context()
	_, r := x.open(ctx)
	defer r.Close()
	ids, err := fields(in.Ids, "ids")
	if err != nil {
		return err
	}
	read := in.Length == nil || in.GetLength() > 0
	whole := in.Length == nil && in.GetOffset() == 0
	for i, id := range ids {
		if i%1000 == 0 {
			if err := r.prepare(ctx, ids[i:min(i+1000, len(ids))], read, whole); err != nil {
				return err
			}
		}
		if f, ok := r.frames[id]; ok {
			if err := sendFrame(out, id, f); err != nil {
				return err
			}
			continue
		}
		data, total, err := r.content(ctx, id, read)
		if isMissing(err) {
			if err := out.Send(&pb.ObjectChunk{Id: id[:], Status: pb.ItemStatus_NOT_FOUND, Final: true}); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		start, end := min(in.GetOffset(), total), total
		if in.Length != nil && in.GetLength() < end-start {
			end = start + in.GetLength()
		}
		for first := true; first || start < end; first = false {
			n := min(end-start, chunk)
			c := &pb.ObjectChunk{Id: id[:], Status: pb.ItemStatus_OK, Encoding: pb.Encoding_RAW, TotalSize: total, AccessClass: accessClass, Offset: start, Final: start+n >= end}
			if n > 0 {
				c.Data = data[start : start+n]
			}
			if err := out.Send(c); err != nil {
				return err
			}
			start += n
		}
	}
	return nil
}

func (r *Repo) has(ctx context.Context, ids []scion.ID) (map[scion.ID]bool, error) {
	found, err := core.Col[[]byte](ctx, r.q, "SELECT x.id "+each("gitness_scion_objects", "id")+" UNION ALL SELECT x.id "+each("gitness_scion_changesets", "id"), r.p.ID, raw(ids))
	out := map[scion.ID]bool{scion.EmptyTree: true}
	for _, b := range found {
		if id, err := scion.ParseID(b); err == nil {
			out[id] = true
		}
	}
	return out, err
}

func (x *rpc) HasObjects(ctx context.Context, in *pb.HasObjectsRequest) (*pb.HasObjectsResponse, error) {
	_, r := x.open(ctx)
	ids, err := fields(in.Ids, "ids")
	if err != nil {
		return nil, err
	}
	found, err := r.has(ctx, ids)
	out := &pb.HasObjectsResponse{}
	for _, id := range ids {
		out.Present = append(out.Present, found[id])
	}
	return out, err
}

func refName(s string) error {
	if s == "" {
		return scion.Invalid("missing_field", "name is required")
	}
	if !scion.ValidRef(s) {
		return scion.Invalid("invalid_ref_name", "invalid ref name")
	}
	return nil
}

func (x *rpc) ResolveRef(ctx context.Context, in *pb.ResolveRefRequest) (*pb.ResolveRefResponse, error) {
	_, r := x.open(ctx)
	if err := refName(in.Name); err != nil {
		return nil, err
	}
	if in.AtVersion != nil {
		id, err := r.At(ctx, in.Name, in.GetAtVersion())
		return &pb.ResolveRefResponse{Target: id[:], Version: in.GetAtVersion()}, err
	}
	ref, err := r.Ref(ctx, in.Name)
	if err == nil && ref == nil {
		set, e := r.Tag(ctx, in.Name)
		if set != nil {
			return &pb.ResolveRefResponse{Target: set.ID[:]}, nil
		}
		if err = e; err == nil {
			err = noRef(in.Name)
		}
	}
	if err != nil {
		return nil, err
	}
	return &pb.ResolveRefResponse{Target: ref.Target[:], Version: ref.Version}, nil
}

// ---- queries

func item(s *Set) *pb.ChangesetItem {
	return &pb.ChangesetItem{Id: s.ID[:], Status: pb.ItemStatus_OK, View: &pb.ChangesetItem_Encoded{Encoded: s.Encoded}, Generation: s.Generation}
}

func (x *rpc) GetChangesets(ctx context.Context, in *pb.GetChangesetsRequest) (*pb.GetChangesetsResponse, error) {
	_, r := x.open(ctx)
	ids, err := fields(in.Ids, "ids")
	if err != nil {
		return nil, err
	}
	found, err := r.Sets(ctx, ids...)
	out := &pb.GetChangesetsResponse{}
	for i, id := range ids {
		if s := found[id]; s != nil {
			out.Items = append(out.Items, item(s))
		} else {
			out.Items = append(out.Items, &pb.ChangesetItem{Id: in.Ids[i], Status: pb.ItemStatus_NOT_FOUND})
		}
	}
	return out, err
}

func (r *Repo) at(ctx context.Context, changeset, path []byte) (*scion.Info, error) {
	s, err := r.changeset(ctx, changeset, "changeset")
	if err != nil {
		return nil, err
	}
	if err := scion.CheckPath(string(path)); err != nil {
		return nil, err
	}
	i, _, err := r.Find(ctx, s.Root, string(path))
	if err == nil && i == nil {
		err = scion.Errorf(scion.NotFound, "path not found")
	}
	return i, err
}

func (x *rpc) ReadPath(in *pb.ReadPathRequest, out grpc.ServerStreamingServer[pb.ReadPathChunk]) error {
	_, r := x.open(out.Context())
	defer r.Close()
	i, err := r.at(out.Context(), in.Changeset, in.Path)
	if err != nil {
		return err
	}
	var data []byte
	if i.Mode != scion.Dir {
		if data, err = r.Blob(out.Context(), i.ID); err != nil {
			return err
		}
	}
	for first := true; first || len(data) > 0; first = false {
		n := min(len(data), chunk)
		c := &pb.ReadPathChunk{Data: data[:n], Final: n == len(data)}
		if first {
			c.Entry = entry(i)
		}
		if err := out.Send(c); err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}

func (x *rpc) ListTree(ctx context.Context, in *pb.ListTreeRequest) (*pb.ListTreeResponse, error) {
	_, r := x.open(ctx)
	i, err := r.at(ctx, in.Changeset, in.Path)
	if err != nil {
		return nil, err
	}
	if i.Mode != scion.Dir {
		return nil, scion.Invalid("invalid_path", "the path is not a directory")
	}
	t, err := r.Tree(ctx, i.ID)
	if err != nil {
		return nil, err
	}
	out := &pb.ListTreeResponse{TreeId: i.ID[:]}
	for k := range t.Entries {
		out.Entries = append(out.Entries, &pb.TreeEntryMsg{Name: []byte(t.Entries[k].Name), Entry: entry(&t.Entries[k].Info)})
	}
	return out, nil
}

func stamp(t scion.Time) *pb.Timestamp {
	return &pb.Timestamp{Seconds: t.Seconds, TzOffsetMinutes: t.Zone}
}

func metaView(id scion.ID, m *scion.Meta) *pb.MetaView {
	v := &pb.MetaView{MetaId: id[:], Author: m.Author, AuthorTime: stamp(m.AuthorTime), Committer: m.Committer, Creator: m.Creator, Message: m.Message}
	if m.CommitterTime != nil {
		v.CommitterTime = stamp(*m.CommitterTime)
	}
	return v
}

func (x *rpc) Log(ctx context.Context, in *pb.LogRequest) (*pb.LogResponse, error) {
	_, r := x.open(ctx)
	from, err := r.changeset(ctx, in.From, "from")
	if err != nil {
		return nil, err
	}
	limit := int(min(in.Limit, 1000))
	if limit == 0 {
		limit = 100
	}
	skip := 0
	if len(in.PageToken) > 0 {
		if skip, err = strconv.Atoi(string(in.PageToken)); err != nil || skip < 0 {
			return nil, scion.Invalid("bad_page_token", "invalid page token")
		}
	}
	if len(in.Path) > 0 {
		if err := scion.CheckPath(string(in.Path)); err != nil {
			return nil, err
		}
	}
	c, err := r.contents()
	if err != nil {
		return nil, err
	}
	history := gitn.Repo{DB: c}
	l, err := history.Log(ctx, []string{from.SHA}, nil, gitn.LogOptions{Path: string(in.Path), Skip: skip, Limit: limit + 1, FirstParent: in.FirstParentOnly, ByGeneration: true})
	if err != nil {
		return nil, err
	}
	var shas []string
	for _, x := range l {
		shas = append(shas, x.SHA)
	}
	out := &pb.LogResponse{}
	if len(shas) > limit {
		shas, out.NextPageToken = shas[:limit], []byte(strconv.Itoa(skip+limit))
	}
	found, err := r.BySHA(ctx, shas...)
	if err != nil {
		return nil, err
	}
	var sets []*Set
	for _, sha := range shas {
		if s := found[sha]; s != nil {
			sets = append(sets, s)
		}
	}
	metas, err := r.Metas(ctx, sets...)
	if err != nil {
		return nil, err
	}
	for _, s := range sets {
		if m := metas[s.Meta]; m != nil {
			out.Entries = append(out.Entries, &pb.LogEntry{Id: s.ID[:], Changeset: item(s), Meta: metaView(s.Meta, m)})
		}
	}
	return out, nil
}

func (x *rpc) Blame(ctx context.Context, in *pb.BlameRequest) (*pb.BlameResponse, error) {
	_, r := x.open(ctx)
	defer r.Close()
	i, err := r.at(ctx, in.Changeset, in.Path)
	if err != nil {
		return nil, err
	}
	if i.Mode == scion.Dir {
		return nil, scion.Invalid("invalid_path", "the path is a directory")
	}
	s, err := r.changeset(ctx, in.Changeset, "changeset")
	if err != nil {
		return nil, err
	}
	c, err := r.contents()
	if err != nil {
		return nil, err
	}
	history := gitn.Repo{DB: c}
	lines, err := history.Blame(ctx, s.SHA, string(in.Path))
	if err != nil {
		return nil, err
	}
	type span struct {
		sha           string
		from, to, len uint32
	}
	var spans []span
	var shas []string
	for i, l := range lines {
		from, to := uint32(l.Line-1), uint32(i) // #nosec G115 -- the lines of a file
		if n := len(spans); n > 0 && spans[n-1].sha == l.SHA && spans[n-1].from+spans[n-1].len == from {
			spans[n-1].len++
			continue
		}
		spans, shas = append(spans, span{l.SHA, from, to, 1}), append(shas, l.SHA)
	}
	found, err := r.BySHA(ctx, shas...)
	if err != nil {
		return nil, err
	}
	out := &pb.BlameResponse{}
	for _, p := range spans {
		if o := found[p.sha]; o != nil {
			out.Ranges = append(out.Ranges, &pb.BlameRangeMsg{StartLine: p.to, LineCount: p.len, OriginChangeset: o.ID[:], OriginStartLine: p.from})
		}
	}
	return out, nil
}

func (x *rpc) Diff(in *pb.DiffRequest, out grpc.ServerStreamingServer[pb.DiffItem]) error {
	ctx := out.Context()
	_, r := x.open(ctx)
	defer r.Close()
	from := scion.EmptyTree
	if len(in.A) > 0 {
		a, err := r.changeset(ctx, in.A, "a")
		if err != nil {
			return err
		}
		from = a.Root
	}
	b, err := r.changeset(ctx, in.B, "b")
	if err != nil {
		return err
	}
	for _, p := range in.Paths {
		if err := scion.CheckPath(string(p)); err != nil {
			return err
		}
	}
	l, err := r.Compare(ctx, from, b.Root)
	if err != nil {
		return err
	}
	for _, d := range l {
		if len(in.Paths) > 0 && !slices.ContainsFunc(in.Paths, func(p []byte) bool {
			return len(p) == 0 || d.Path == string(p) || strings.HasPrefix(d.Path, string(p)+"/")
		}) {
			continue
		}
		m := &pb.DiffItem{Path: []byte(d.Path), OldEntry: entry(d.Old), NewEntry: entry(d.New)}
		if in.IncludeContentHunks && (d.Old == nil || d.New == nil || d.Old.ID != d.New.ID) {
			if err := r.hunks(ctx, d, m); err != nil {
				return err
			}
		}
		if err := out.Send(m); err != nil {
			return err
		}
	}
	return nil
}

func (r *Repo) hunks(ctx context.Context, d Difference, m *pb.DiffItem) error {
	var texts [2][]byte
	for i, f := range []*scion.Info{d.Old, d.New} {
		if f == nil {
			continue
		}
		if f.Size > scion.MaxText {
			m.Binary = true
			return nil
		}
		data, err := r.Blob(ctx, f.ID)
		if err != nil {
			return err
		}
		if scion.Binary(data) {
			m.Binary = true
			return nil
		}
		texts[i] = data
	}
	for _, h := range scion.Hunks(texts[0], texts[1], 3) {
		m.Hunks = append(m.Hunks, &pb.TextHunkMsg{OldStart: h.OldStart, OldLines: h.OldLines, NewStart: h.NewStart, NewLines: h.NewLines, Lines: h.Lines})
	}
	return nil
}

func (r *Repo) two(ctx context.Context, a, b []byte, names ...string) (*Set, *Set, error) {
	x, err := r.changeset(ctx, a, names[0])
	if err != nil {
		return nil, nil, err
	}
	y, err := r.changeset(ctx, b, names[1])
	return x, y, err
}

func (x *rpc) IsAncestor(ctx context.Context, in *pb.IsAncestorRequest) (*pb.IsAncestorResponse, error) {
	_, r := x.open(ctx)
	a, b, err := r.two(ctx, in.A, in.B, "a", "b")
	if err != nil {
		return nil, err
	}
	return &pb.IsAncestorResponse{Result: r.ancestor(ctx, a, b)}, nil
}

func (x *rpc) MergeBase(ctx context.Context, in *pb.MergeBaseRequest) (*pb.MergeBaseResponse, error) {
	_, r := x.open(ctx)
	a, b, err := r.two(ctx, in.A, in.B, "a", "b")
	if err != nil {
		return nil, err
	}
	l, err := r.bases(ctx, a, b)
	out := &pb.MergeBaseResponse{}
	for _, s := range l {
		out.Bases = append(out.Bases, s.ID[:])
	}
	return out, err
}

func (x *rpc) Resolve(ctx context.Context, in *pb.ResolveRequest) (*pb.ResolveResponse, error) {
	_, r := x.open(ctx)
	s, err := r.Resolve(ctx, in.Revision)
	if err != nil {
		return nil, err
	}
	return &pb.ResolveResponse{Changeset: s.ID[:]}, nil
}

func (x *rpc) GetDerived(context.Context, *pb.GetDerivedRequest) (*pb.GetDerivedResponse, error) {
	return nil, scion.Errorf(scion.NotFound, "no derived data here")
}

// ---- writes

func (x *rpc) UploadObjects(in grpc.ClientStreamingServer[pb.UploadItem, pb.UploadObjectsResponse]) error {
	ctx := in.Context()
	_, r, err := x.writer(ctx)
	if err != nil {
		return err
	}
	defer r.Close()
	out := &pb.UploadObjectsResponse{}
	for {
		m, err := in.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		res := &pb.UploadResult{Id: m.Id, Status: pb.ItemStatus_OK}
		if err := r.receive(m); err != nil {
			var e *scion.Error
			if !errors.As(err, &e) {
				return err
			}
			res.Status, res.ErrorCode, res.Message = pb.ItemStatus_ITEM_STATUS_UNSPECIFIED, e.Code, e.Message
		}
		out.Results = append(out.Results, res)
		if len(r.pending) >= 1000 || r.size >= 4*looseBatch {
			if err := r.flush(ctx); err != nil {
				return err
			}
		}
	}
	if err := r.flush(ctx); err != nil {
		return err
	}
	return in.SendAndClose(out)
}

func (r *Repo) receive(m *pb.UploadItem) error {
	id, err := field(m.Id, "id")
	if err != nil {
		return err
	}
	if uint32(id.Kind()) != m.Kind {
		return scion.Invalid("invalid_kind", "the kind %d does not match the id", m.Kind)
	}
	if id.Kind() != scion.Blob && id.Kind() != scion.TreeKind {
		return scion.Invalid("invalid_kind", "objects of kind %d cannot be uploaded", m.Kind)
	}
	if len(m.Data) > scion.MaxBlob {
		return scion.TooBig("max_blob_bytes", scion.MaxBlob, len(m.Data))
	}
	if scion.HashID(id.Kind(), m.Data) != id {
		return scion.Errorf(scion.Integrity, "the content does not match its id")
	}
	if id.Kind() == scion.Blob {
		_, err := r.putBlob(m.Data)
		return err
	}
	if _, err := scion.DecodeTree(m.Data); err != nil {
		return err
	}
	// Its git form comes with the first changeset which has it.
	r.pending = append(r.pending, row{id: id, size: uint64(len(m.Data)), data: m.Data})
	return nil
}

func metaOf(m *pb.MetaFields) (scion.Meta, error) {
	if m == nil {
		return scion.Meta{}, scion.Invalid("missing_field", "meta_fields is required")
	}
	if m.AuthorTime == nil {
		return scion.Meta{}, scion.Invalid("missing_field", "meta_fields.author_time is required")
	}
	out := scion.Meta{Author: m.Author, AuthorTime: scion.Time{Seconds: m.AuthorTime.Seconds, Zone: m.AuthorTime.TzOffsetMinutes}, Committer: m.Committer, Message: m.Message}
	if t := m.CommitterTime; t != nil {
		out.CommitterTime = &scion.Time{Seconds: t.Seconds, Zone: t.TzOffsetMinutes}
	}
	for i, e := range m.Extensions {
		if i > 0 && e.Tag <= m.Extensions[i-1].Tag {
			return out, scion.Invalid("unsorted", "the extensions aren't sorted")
		}
		if e.Tag%2 == 1 {
			return out, scion.Invalid("unknown_critical_extension", "unknown critical extension %d", e.Tag)
		}
		out.Ext = append(out.Ext, scion.Extension{Tag: e.Tag, Value: e.Value})
	}
	return out, nil
}

func changeOf(b []byte) (c scion.ChangeID, err error) {
	if len(b) == 0 {
		return c, scion.Invalid("missing_field", "change_id is required")
	}
	if len(b) != len(c) {
		return c, scion.Invalid("missing_field", "change_id has 16 bytes, got %d", len(b))
	}
	copy(c[:], b)
	return c, nil
}

func (x *rpc) CreateChangeset(ctx context.Context, in *pb.CreateChangesetRequest) (*pb.CreateChangesetResponse, error) {
	c, r, err := x.writer(ctx)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	n := NewChange{Import: in.ImportMode}
	if n.Parents, err = fields(in.Parents, "parents"); err != nil {
		return nil, err
	}
	for _, p := range n.Parents {
		if err := ofKind(p, scion.ChangesetKind, "parents"); err != nil {
			return nil, err
		}
	}
	if n.Meta, err = metaOf(in.MetaFields); err != nil {
		return nil, err
	}
	if n.Change, err = changeOf(in.ChangeId); err != nil {
		return nil, err
	}
	if in.ExpectedRootTree != nil {
		id, err := field(in.ExpectedRootTree, "expected_root_tree")
		if err != nil {
			return nil, err
		}
		n.Expected = &id
	}
	for i, d := range in.Delta {
		change := scion.Change{Path: string(d.Path)}
		switch d.Op {
		case 1:
			id, err := field(d.Id, "delta entry "+strconv.Itoa(i)+": id")
			if err != nil {
				return nil, err
			}
			if d.Mode < uint32(scion.File) || d.Mode > uint32(scion.Dir) {
				return nil, scion.Invalid("invalid_mode", "delta entry %d: unknown mode %d", i, d.Mode)
			}
			change.File = &scion.Info{Mode: scion.Mode(d.Mode), ID: id, Size: d.Size} // #nosec G115 -- checked above
		case 2:
		default:
			return nil, scion.Invalid("invalid_mode", "delta entry %d: unknown operation %d", i, d.Op)
		}
		n.Delta = append(n.Delta, change)
	}
	s, err := r.Create(ctx, n)
	if err != nil {
		return nil, err
	}
	if !in.ImportMode {
		if err := x.follow(ctx, c, r, s); err != nil {
			return nil, err
		}
	}
	return &pb.CreateChangesetResponse{ChangesetId: s.ID[:], RootTree: s.Root[:], MetaId: s.Meta[:]}, nil
}

// ReviewBranch is the branch of the merge request of a change: it follows its revisions.
func ReviewBranch(c scion.ChangeID) string { return ReviewPrefix + c.String()[:12] }

// ReviewPrefix is the beginning of these branches.
const ReviewPrefix = "changes/"

// follow moves the merge request of a change to its new revision.
func (x *rpc) follow(ctx context.Context, c *Session, r *Repo, s *Set) error {
	name := ReviewBranch(s.Change)
	ref, err := r.Ref(ctx, name)
	if err != nil || ref == nil || ref.Target == s.ID {
		return err
	}
	if err := x.allowed(ctx, c, r, name, ref, s.ID, true); err != nil {
		return err
	}
	_, change, err := r.move(ctx, name, func(_ context.Context, cur *Ref) (scion.ID, []Landed, error) {
		if cur == nil {
			return scion.ID{}, nil, nil // merged or deleted meanwhile
		}
		return s.ID, nil, nil
	})
	if err == nil {
		x.moved(ctx, c, change)
	}
	return err
}

func (x *rpc) Rebase(ctx context.Context, in *pb.RebaseRequest) (*pb.RebaseResponse, error) {
	c, r, err := x.writer(ctx)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	s, onto, err := r.two(ctx, in.Changeset, in.Onto, "changeset", "onto")
	if err != nil {
		return nil, err
	}
	if s, err = r.Rebase(ctx, s, onto); err != nil {
		return nil, err
	}
	if err := x.follow(ctx, c, r, s); err != nil {
		return nil, err
	}
	return &pb.RebaseResponse{ChangesetId: s.ID[:]}, nil
}

func (x *rpc) Merge(ctx context.Context, in *pb.MergeRequest) (*pb.MergeResponse, error) {
	c, r, err := x.writer(ctx)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	a, b, err := r.two(ctx, in.A, in.B, "a", "b")
	if err != nil {
		return nil, err
	}
	m, err := metaOf(in.MetaFields)
	if err != nil {
		return nil, err
	}
	change, err := changeOf(in.ChangeId)
	if err != nil {
		return nil, err
	}
	s, err := r.Merge(ctx, a, b, m, change)
	if err != nil {
		return nil, err
	}
	if err := x.follow(ctx, c, r, s); err != nil {
		return nil, err
	}
	return &pb.MergeResponse{ChangesetId: s.ID[:]}, nil
}

// allowed applies the rules of the protected branches.
func (x *rpc) allowed(ctx context.Context, c *Session, r *Repo, name string, cur *Ref, target scion.ID, force bool) error {
	if cur == nil && !target.IsZero() && r.git.Ref(ctx, "refs/tags/"+name) != "" { // checked out by its name
		return scion.Invalid("ref_exists", "%s is a tag, which doesn't move: give a branch", name)
	}
	change := core.RefChange{Old: strings.Repeat("0", 40), New: strings.Repeat("0", 40), Ref: "refs/heads/" + name}
	if cur != nil {
		change.Old = strings.Repeat("1", 40)
	}
	if !target.IsZero() {
		change.New = strings.Repeat("1", 40)
	}
	return x.s.CanUpdateRef(ctx, c.Project, c.By.User, c.Level, change, false, func() bool {
		if !force || cur == nil || target.IsZero() {
			return false
		}
		l, err := r.Sets(ctx, cur.Target, target)
		if old := l[cur.Target]; err == nil && old != nil && len(old.Parents) == 0 && old.Root == scion.EmptyTree {
			return false // the empty root of a new project: a first import replaces it
		}
		return err != nil || l[cur.Target] == nil || l[target] == nil || !r.ancestor(ctx, l[cur.Target], l[target])
	})
}

func (x *rpc) moved(ctx context.Context, c *Session, change core.RefChange) {
	if change.Old != change.New {
		x.s.AfterPush(context.WithoutCancel(ctx), c.Project, c.By.User, change)
	}
}

func (x *rpc) change(ctx context.Context, name string, target scion.ID, force bool) (*Session, *Repo, error) {
	c, r, err := x.writer(ctx)
	if err != nil {
		return nil, nil, err
	}
	if err := refName(name); err != nil {
		return nil, nil, err
	}
	cur, err := r.Ref(ctx, name)
	if err != nil {
		return nil, nil, err
	}
	return c, r, x.allowed(ctx, c, r, name, cur, target, force)
}

func landedEntries(l []Landed) (out []*pb.LandedEntry) {
	for i := range l {
		out = append(out, &pb.LandedEntry{ChangeId: l[i].Change[:], Source: l[i].Source[:], Result: l[i].Result[:]})
	}
	return out
}

func (x *rpc) Land(ctx context.Context, in *pb.LandRequest) (*pb.LandResponse, error) {
	head, err := field(in.Head, "head")
	if err != nil {
		return nil, err
	}
	if err := ofKind(head, scion.ChangesetKind, "head"); err != nil {
		return nil, err
	}
	c, r, err := x.change(ctx, in.Ref, head, false)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	res, err := r.Land(ctx, in.Ref, head, in.AllowEmpty, true)
	if err != nil {
		return nil, err
	}
	x.moved(ctx, c, res.Change)
	return &pb.LandResponse{Target: res.Target[:], Version: res.Version, Landed: landedEntries(res.Landed)}, nil
}

func (x *rpc) UpdateRef(ctx context.Context, in *pb.UpdateRefRequest) (*pb.UpdateRefResponse, error) {
	target, err := field(in.NewTarget, "new_target")
	if err != nil {
		return nil, err
	}
	if err := ofKind(target, scion.ChangesetKind, "new_target"); err != nil {
		return nil, err
	}
	c, r, err := x.change(ctx, in.Name, target, in.AllowNonFastForward)
	if err != nil {
		return nil, err
	}
	version, change, err := r.UpdateRef(ctx, in.Name, in.ExpectedVersion, target, in.AllowNonFastForward)
	if err != nil {
		return nil, err
	}
	x.moved(ctx, c, change)
	return &pb.UpdateRefResponse{Version: version}, nil
}

func (x *rpc) CreateRef(ctx context.Context, in *pb.CreateRefRequest) (*pb.CreateRefResponse, error) {
	target, err := field(in.Target, "target")
	if err != nil {
		return nil, err
	}
	if err := ofKind(target, scion.ChangesetKind, "target"); err != nil {
		return nil, err
	}
	c, r, err := x.change(ctx, in.Name, target, false)
	if err != nil {
		return nil, err
	}
	version, change, err := r.CreateRef(ctx, in.Name, target)
	if err != nil {
		return nil, err
	}
	x.moved(ctx, c, change)
	return &pb.CreateRefResponse{Version: version}, nil
}

func (x *rpc) DeleteRef(ctx context.Context, in *pb.DeleteRefRequest) (*pb.DeleteRefResponse, error) {
	c, r, err := x.change(ctx, in.Name, scion.ID{}, false)
	if err != nil {
		return nil, err
	}
	change, err := r.DeleteRef(ctx, in.Name, in.ExpectedVersion)
	if err != nil {
		return nil, err
	}
	x.moved(ctx, c, change)
	return &pb.DeleteRefResponse{}, nil
}

func (x *rpc) GetRefLog(ctx context.Context, in *pb.GetRefLogRequest) (*pb.GetRefLogResponse, error) {
	_, r := x.open(ctx)
	if err := refName(in.Name); err != nil {
		return nil, err
	}
	limit := int(min(in.Limit, 10_000))
	if limit == 0 {
		limit = 1000
	}
	l, err := r.RefLog(ctx, in.Name, in.FromVersion, limit)
	out := &pb.GetRefLogResponse{}
	for _, e := range l {
		out.Entries = append(out.Entries, &pb.RefLogEntryMsg{Version: e.Version, OldTarget: e.Old, NewTarget: e.New, Principal: e.Principal, AtUnixMs: e.At.UnixMilli(), Landed: landedEntries(e.Landed)})
	}
	return out, err
}

// ---- sign-in

func (x *rpc) Login(ctx context.Context, in *pb.LoginRequest) (*pb.LoginResponse, error) {
	var project, secret string
	switch c := in.Credential.(type) {
	case *pb.LoginRequest_GithubAccessToken: // of the approval in the browser
		project, secret = splitDevice(c.GithubAccessToken)
	case *pb.LoginRequest_Service:
		project, secret = c.Service.GetServiceName(), c.Service.GetServiceSecret()
	default:
		return nil, scion.Invalid("missing_field", "credential is required")
	}
	c, err := x.s.Login(ctx, project, secret)
	if err != nil {
		return nil, err
	}
	tr := core.TrailOf(ctx)
	tr.User, tr.Via, tr.Token, tr.Known, tr.Target = c.By.User, "scion", c.With, true, c.Project.FullPath
	return &pb.LoginResponse{Token: c.Token, Principal: c.By.Name, ExpiresAtUnix: c.Expires.Unix()}, nil
}

func (x *rpc) WhoAmI(ctx context.Context, _ *pb.WhoAmIRequest) (*pb.WhoAmIResponse, error) {
	c, _ := x.open(ctx)
	return &pb.WhoAmIResponse{Principal: c.By.Name, ExpiresAtUnix: c.Expires.Unix()}, nil
}

func (x *rpc) CheckAccess(ctx context.Context, in *pb.CheckAccessRequest) (*pb.CheckAccessResponse, error) {
	c, r := x.open(ctx)
	if in.SubjectToken == "" {
		return nil, scion.Invalid("missing_field", "subject_token is required")
	}
	subject, err := x.s.session(ctx, in.SubjectToken)
	if err != nil {
		return nil, err
	}
	ids, err := fields(in.ObjectIds, "object_ids")
	if err != nil {
		return nil, err
	}
	found, err := r.has(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := &pb.CheckAccessResponse{}
	for _, id := range ids {
		ok, class := found[id] && subject.Project.ID == c.Project.ID, pb.AccessClass_ACCESS_CLASS_UNSPECIFIED
		if ok {
			class = accessClass
		}
		out.Allowed, out.AccessClass = append(out.Allowed, ok), append(out.AccessClass, class)
	}
	return out, nil
}

func (x *rpc) ListRedactions(context.Context, *pb.ListRedactionsRequest) (*pb.ListRedactionsResponse, error) {
	return &pb.ListRedactionsResponse{}, nil
}
