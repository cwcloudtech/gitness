package gitserver

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"gitness-api/internal/core"
	"gitness-api/internal/gitx"
	"gitness-api/internal/httpx"
)

// hostKeys are the keys which were found in the directory, or a new one written there.
func hostKeys(found [][]byte, dir string) ([]ssh.Signer, error) {
	var keys []ssh.Signer
	for _, raw := range found {
		k, err := ssh.ParsePrivateKey(raw)
		if err != nil {
			return nil, fmt.Errorf("a key of %s: %w", dir, err)
		}
		keys = append(keys, k)
	}
	if len(keys) > 0 {
		return keys, nil
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	block, err := ssh.MarshalPrivateKey(priv, "gitness")
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// Several instances may do it at once: the first one wins, the others read its key.
	name := filepath.Join(dir, "ssh_host_ed25519_key")
	mine := fmt.Sprintf("%s.%d.%d", name, os.Getpid(), time.Now().UnixNano())
	if err := os.WriteFile(mine, pem.EncodeToMemory(block), 0o600); err != nil {
		return nil, err
	}
	defer os.Remove(mine) //nolint:errcheck
	if err := os.Link(mine, name); err != nil && !os.IsExist(err) {
		return nil, err
	}
	raw, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	k, err := ssh.ParsePrivateKey(raw)
	return []ssh.Signer{k}, err
}

type sshKey struct {
	ID     int64
	UserID *int64
	Type   *string
}

// ListenSSH serves git over SSH until the context ends.
func (s *Server) ListenSSH(ctx context.Context, addr string) error {
	keys, err := hostKeys(s.App.Cfg.SSHHostKeys, s.App.Cfg.SSHHostKeyDir)
	if err != nil {
		return err
	}
	cfg := &ssh.ServerConfig{ServerVersion: "SSH-2.0-gitness", MaxAuthTries: 10,
		PublicKeyCallback: func(meta ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			sum := sha256.Sum256(key.Marshal())
			k, err := core.Row[sshKey](ctx, s.App.Pool, `SELECT id, user_id, type FROM keys WHERE fingerprint_sha256 = $1 AND (expires_at IS NULL OR expires_at > now()) LIMIT 1`, sum[:])
			if err != nil {
				slog.Error("SSH key lookup failed", "error", err)
			}
			if err != nil || k == nil {
				return nil, errors.New("unknown key")
			}
			return &ssh.Permissions{Extensions: map[string]string{"key": strconv.FormatInt(k.ID, 10)}}, nil
		}}
	for _, k := range keys {
		cfg.AddHostKey(k)
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	go func() { <-ctx.Done(); _ = l.Close() }()
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				if ctx.Err() == nil {
					slog.Error("SSH stopped", "error", err)
				}
				return
			}
			go s.serveSSH(ctx, conn, cfg)
		}
	}()
	return nil
}

func (s *Server) serveSSH(ctx context.Context, conn net.Conn, cfg *ssh.ServerConfig) {
	defer conn.Close()
	defer func() {
		if v := recover(); v != nil {
			slog.Error("SSH connection failed", "panic", v)
		}
	}()
	if ip := httpx.PeerIP(conn.RemoteAddr().String()); s.App.Banned(ctx, ip) {
		s.App.Refused(ip, "SSH", "")
		return
	}
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	sc, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		return
	}
	_ = conn.SetDeadline(time.Time{})
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		if nc.ChannelType() != "session" {
			_ = nc.Reject(ssh.UnknownChannelType, "only sessions are served")
			continue
		}
		ch, reqs, err := nc.Accept()
		if err != nil {
			return
		}
		go s.session(ctx, sc, ch, reqs)
	}
}

var gitCommand = regexp.MustCompile(`^git[- ](upload-pack|receive-pack|upload-archive) '?/?([^']+?)'?$`)

func (s *Server) session(ctx context.Context, sc *ssh.ServerConn, ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer ch.Close()
	var env []string
	for req := range reqs {
		switch req.Type {
		case "env":
			var kv struct{ Name, Value string }
			if ssh.Unmarshal(req.Payload, &kv) == nil && kv.Name == "GIT_PROTOCOL" && !strings.ContainsAny(kv.Value, "\n\x00") {
				env = append(env, "GIT_PROTOCOL="+kv.Value)
			}
			_ = req.Reply(true, nil)
		case "shell", "exec":
			_ = req.Reply(true, nil)
			var cmd struct{ Command string }
			_ = ssh.Unmarshal(req.Payload, &cmd)
			go func() { // the requests keep being read: a client may send signals
				for r := range reqs {
					_ = r.Reply(false, nil)
				}
			}()
			code := s.exec(ctx, sc, ch, cmd.Command, env)
			_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Code uint32 }{uint32(code)})) // #nosec G115 -- the exit code of a process
			return
		default:
			_ = req.Reply(false, nil)
		}
	}
}

func (s *Server) exec(ctx context.Context, sc *ssh.ServerConn, ch ssh.Channel, command string, env []string) (code int) {
	start := time.Now()
	tr := &core.Trail{IP: httpx.PeerIP(sc.RemoteAddr().String()), CID: httpx.NewID(), Path: command}
	defer func() {
		if tr.Status = 200; code != 0 {
			tr.Status = 403
		}
		tr.Took = time.Since(start)
		s.App.Track(tr)
	}()
	say := func(text string) int {
		fmt.Fprintf(ch.Stderr(), "remote: %s\n", text)
		return 1
	}
	k, err := core.Row[sshKey](ctx, s.App.Pool, `UPDATE keys SET last_used_at = now() WHERE id = $1 RETURNING id, user_id, type`, sc.Permissions.Extensions["key"])
	if err != nil || k == nil {
		return say("ERROR: the key can't be checked")
	}
	x := &core.Auth{}
	if k.UserID != nil {
		if x.User, err = s.App.UserByID(ctx, *k.UserID); err != nil || x.User != nil && !x.User.Active() {
			return say("ERROR: Your account has been blocked.")
		}
	}
	tr.User, tr.Via, tr.Known = x.User, "ssh", x.User != nil && core.Deref(k.Type) != "DeployKey"
	m := gitCommand.FindStringSubmatch(command)
	if m == nil {
		if x.User != nil {
			fmt.Fprintf(ch, "Welcome to GitLab, @%s!\n", x.User.Username)
			return 0
		}
		return say("ERROR: only git is served here")
	}
	service, write := m[1], m[1] == "receive-pack"
	if write {
		tr.Action, tr.Target = core.ActionPush, strings.TrimSuffix(strings.Trim(m[2], "/"), ".git")
	}
	var t *target
	if core.Deref(k.Type) == "DeployKey" {
		t, err = s.openDeployKey(ctx, k.ID, m[2], write)
	} else {
		t, err = s.open(ctx, x, m[2], write)
	}
	if err != nil {
		if errors.Is(err, errForbidden) || errors.Is(err, errImporting) {
			return say("ERROR: " + err.Error())
		}
		if !errors.Is(err, gitx.ErrNotFound) {
			slog.Error("git request failed", "error", err)
		}
		return say("ERROR: The project you were looking for could not be found or you don't have permission to view it.")
	}
	if write && x.User == nil {
		return say("ERROR: this key has no owner anymore")
	}
	if t.repo.Native != nil {
		n := s.native(t, x.User, protocolOf(env), ch, ch, false)
		err := n.advertise(ctx, service)
		if err == nil {
			err = n.run(ctx, service)
		}
		if s.report(ctx, err, service, m[2]); err != nil {
			return 1
		}
		return 0
	}
	if write {
		extra, end := s.begin(ctx, t, x.User)
		defer end()
		env = append(env, extra...)
	}
	cmdCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := t.repo.Command(cmdCtx, env, s.args(service, t.repo.Dir)...)
	in, err := cmd.StdinPipe()
	if err != nil {
		return say("ERROR: internal error")
	}
	cmd.Stderr = ch.Stderr()
	go func() { _, _ = io.Copy(in, ch); _ = in.Close() }()
	if err := gitx.Stream(cmdCtx, cmd, ch); err != nil {
		s.report(ctx, err, service, m[2])
		if cmd.ProcessState == nil {
			return say("ERROR: internal error")
		}
		return max(cmd.ProcessState.ExitCode(), 1)
	}
	return 0
}

func protocolOf(env []string) string {
	for _, x := range env {
		if v, ok := strings.CutPrefix(x, "GIT_PROTOCOL="); ok {
			return v
		}
	}
	return ""
}

// openDeployKey gives a deploy key access to its projects. It pushes as its creator.
func (s *Server) openDeployKey(ctx context.Context, key int64, path string, write bool) (*target, error) {
	p, err := s.App.ProjectByRef(ctx, strings.TrimSuffix(strings.Trim(path, "/"), ".git"))
	if err != nil || p == nil {
		return nil, errors.Join(gitx.ErrNotFound, err)
	}
	canPush, err := core.Col[bool](ctx, s.App.Pool, `SELECT can_push FROM deploy_keys_projects WHERE deploy_key_id = $1 AND project_id = $2`, key, p.ID)
	if err != nil || len(canPush) == 0 {
		return nil, errors.Join(gitx.ErrNotFound, err)
	}
	if write && !canPush[0] {
		return nil, errForbidden
	}
	return &target{project: p, repo: s.App.Repo(p), level: core.Developer}, nil
}
