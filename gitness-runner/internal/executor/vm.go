package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"gitness-runner/internal/config"
)

// vm runs a job in a virtual machine cloned from the one of the operator, over SSH.
type vm struct {
	machine
	driver  vmDriver
	name    string
	started bool
}

// vmDriver is a virtualization program.
type vmDriver interface {
	exists(ctx context.Context, name string) bool
	create(ctx context.Context, name string) error
	// restore goes back to the snapshot of the started machine.
	restore(ctx context.Context, name string) error
	start(ctx context.Context, name string) error
	snapshot(ctx context.Context, name string) error
	address(ctx context.Context, name string) (string, error)
	stop(ctx context.Context, name string)
	remove(ctx context.Context, name string)
}

// Two clones of the same machine at once fail.
var cloning sync.Mutex

func (v *vm) Prepare(ctx context.Context) error {
	if v.conf.VM.BaseName == "" {
		return errors.New("GITNESS_RUNNER_VM_BASE_NAME is needed")
	}
	v.Cleanup(ctx)
	v.name = fmt.Sprintf("%s-runner-%s-concurrent-%s", v.conf.VM.BaseName, strings.ToLower(v.job.RunnerID), v.job.Vars.Get("CI_CONCURRENT_ID"))
	if v.driver.exists(ctx, v.name) {
		if !v.conf.VM.DisableSnapshots {
			v.job.printf("Restoring the virtual machine %s from its snapshot...", v.name)
			err := v.driver.restore(ctx, v.name)
			if err == nil {
				if err = v.boot(ctx); err == nil {
					return nil
				}
			}
			v.job.printf("The virtual machine can't be restored: %v", err)
		}
		v.driver.stop(ctx, v.name)
		v.driver.remove(ctx, v.name)
	}
	v.job.printf("Creating the virtual machine %s from %s...", v.name, v.conf.VM.BaseName)
	cloning.Lock()
	err := v.driver.create(ctx, v.name)
	cloning.Unlock()
	if err != nil {
		return err
	}
	if err := v.boot(ctx); err != nil {
		v.driver.stop(ctx, v.name)
		v.driver.remove(ctx, v.name)
		return err
	}
	if v.conf.VM.DisableSnapshots {
		return nil
	}
	v.job.printf("Taking a snapshot of the virtual machine for the next jobs...")
	return v.driver.snapshot(ctx, v.name)
}

// boot starts the machine and connects to it.
func (v *vm) boot(ctx context.Context) error {
	v.started = true
	if err := v.driver.start(ctx, v.name); err != nil {
		return err
	}
	limit, cancel := context.WithTimeout(ctx, v.conf.SSH.Timeout)
	defer cancel()
	for {
		address, err := v.driver.address(limit, v.name)
		if err == nil {
			return v.connect(ctx, address, v.conf.SSH.Port)
		}
		select {
		case <-limit.Done():
			return fmt.Errorf("the virtual machine has no address: %w", err)
		case <-time.After(2 * time.Second):
		}
	}
}

func (v *vm) Cleanup(ctx context.Context) {
	v.leave(ctx)
	if !v.started {
		return
	}
	v.started = false
	v.driver.stop(ctx, v.name)
	if v.conf.VM.DisableSnapshots {
		v.driver.remove(ctx, v.name)
	}
}

func command(ctx context.Context, name string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		return text, fmt.Errorf("%s %s: %w: %s", name, args[0], err, text)
	}
	return text, nil
}

type virtualbox struct{ conf config.VM }

func (v virtualbox) manage(ctx context.Context, args ...string) (string, error) {
	return command(ctx, "VBoxManage", args...)
}

func (v virtualbox) exists(ctx context.Context, name string) bool {
	_, err := v.manage(ctx, "showvminfo", name)
	return err == nil
}

var currentSnapshot = regexp.MustCompile(`(?m)^CurrentSnapshotName="([^"]+)"`)

func (v virtualbox) create(ctx context.Context, name string) error {
	base := v.conf.BaseName
	snapshot := v.conf.BaseSnapshot
	if snapshot == "" {
		out, _ := v.manage(ctx, "snapshot", base, "list", "--machinereadable")
		if m := currentSnapshot.FindStringSubmatch(out); m != nil {
			snapshot = m[1]
		} else {
			snapshot = "Base State"
			if _, err := v.manage(ctx, "snapshot", base, "take", snapshot); err != nil {
				return err
			}
		}
	}
	args := []string{"clonevm", base, "--mode", "machine", "--name", name, "--register", "--snapshot", snapshot, "--options", "link"}
	if v.conf.BaseFolder != "" {
		args = append(args, "--basefolder", v.conf.BaseFolder)
	}
	if _, err := v.manage(ctx, args...); err != nil {
		return err
	}
	l, err := net.Listen("tcp", "127.0.0.1:0") // a free port
	if err != nil {
		return err
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	_, err = v.manage(ctx, "modifyvm", name, "--natpf1", fmt.Sprintf("guestssh,tcp,127.0.0.1,%d,,22", port))
	return err
}

func (v virtualbox) restore(ctx context.Context, name string) error {
	v.stop(ctx, name) // left by a runner that was killed
	_, err := v.manage(ctx, "snapshot", name, "restorecurrent")
	return err
}

func (v virtualbox) start(ctx context.Context, name string) error {
	_, err := v.manage(ctx, "startvm", name, "--type", v.conf.StartType)
	return err
}

func (v virtualbox) snapshot(ctx context.Context, name string) error {
	_, err := v.manage(ctx, "snapshot", name, "take", "Started")
	return err
}

var sshRule = regexp.MustCompile(`"guestssh,tcp,[^,]*,(\d+),`)

func (v virtualbox) address(ctx context.Context, name string) (string, error) {
	out, err := v.manage(ctx, "showvminfo", name, "--machinereadable")
	if err != nil {
		return "", err
	}
	m := sshRule.FindStringSubmatch(out)
	if m == nil {
		return "", errors.New("no port is forwarded to its SSH server")
	}
	return "127.0.0.1:" + m[1], nil
}

var stopped = regexp.MustCompile(`(?m)^VMState="(poweroff|saved|aborted|aborted-saved)"`)

func (v virtualbox) stop(ctx context.Context, name string) {
	if out, _ := v.manage(ctx, "showvminfo", name, "--machinereadable"); stopped.MatchString(out) {
		return
	}
	_, _ = v.manage(ctx, "controlvm", name, "poweroff")
	for range 20 { // its lock is released a little later
		if out, err := v.manage(ctx, "showvminfo", name, "--machinereadable"); err != nil || stopped.MatchString(out) {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func (v virtualbox) remove(ctx context.Context, name string) {
	_, _ = v.manage(ctx, "unregistervm", name, "--delete")
}

type parallels struct{ conf config.VM }

func (p parallels) ctl(ctx context.Context, args ...string) (string, error) {
	return command(ctx, "prlctl", args...)
}

func (p parallels) exists(ctx context.Context, name string) bool {
	_, err := p.ctl(ctx, "list", name, "--no-header", "--output", "status")
	return err == nil
}

func (p parallels) create(ctx context.Context, name string) error {
	template := p.conf.TemplateName
	if template == "" {
		template = p.conf.BaseName + "-template"
	}
	if !p.exists(ctx, template) {
		if _, err := p.ctl(ctx, "clone", p.conf.BaseName, "--name", template, "--template", "--linked"); err != nil {
			return err
		}
	}
	_, err := p.ctl(ctx, "create", name, "--ostemplate", template)
	return err
}

var currentID = regexp.MustCompile(`(?m)\*(\{[0-9a-fA-F-]+\})`)

func (p parallels) restore(ctx context.Context, name string) error {
	out, err := p.ctl(ctx, "snapshot-list", name)
	if err != nil {
		return err
	}
	m := currentID.FindStringSubmatch(out)
	if m == nil {
		return errors.New("no snapshot")
	}
	_, err = p.ctl(ctx, "snapshot-switch", name, "--id", m[1])
	return err
}

func (p parallels) start(ctx context.Context, name string) error {
	if out, _ := p.ctl(ctx, "list", name, "--no-header", "--output", "status"); out != "running" {
		if _, err := p.ctl(ctx, "start", name); err != nil {
			return err
		}
	}
	for {
		_, err := p.ctl(ctx, "exec", name, "exit", "0")
		if err == nil {
			break
		}
		select {
		case <-ctx.Done():
			return errors.Join(context.Cause(ctx), err)
		case <-time.After(2 * time.Second):
		}
	}
	if p.conf.TimeServer != "" { // the clock is the one of the snapshot
		_, _ = p.ctl(ctx, "exec", name, "sudo sntp -sS "+quote(p.conf.TimeServer)+" || sudo ntpdate -u "+quote(p.conf.TimeServer))
	}
	return nil
}

func (p parallels) snapshot(ctx context.Context, name string) error {
	_, err := p.ctl(ctx, "snapshot", name, "--name", "Started")
	return err
}

func (p parallels) address(ctx context.Context, name string) (string, error) {
	out, err := p.ctl(ctx, "list", name, "-a", "-f", "--json")
	if err != nil {
		return "", err
	}
	var list []struct {
		IP string `json:"ip_configured"`
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return "", err
	}
	if len(list) == 0 || net.ParseIP(list[0].IP) == nil {
		return "", errors.New("it has no IP address yet")
	}
	return list[0].IP, nil
}

func (p parallels) stop(ctx context.Context, name string) { _, _ = p.ctl(ctx, "stop", name, "--kill") }

func (p parallels) remove(ctx context.Context, name string) {
	_, _ = p.ctl(ctx, "delete", name)
	_, _ = p.ctl(ctx, "unregister", name)
}
