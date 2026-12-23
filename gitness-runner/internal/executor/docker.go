package executor

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"gitness-runner/internal/config"
	"gitness-runner/internal/docker"
	"gitness-runner/internal/helper"
	"gitness-runner/internal/vars"
)

const label = "gitness.runner"

// dockerExec runs a job in containers that share a volume: the scripts in the job's image, the rest in the helper's.
type dockerExec struct {
	conf          config.Config
	job           *Job
	c             *docker.Client
	prefix        string
	network       string // of the job, empty when the network is one of docker's modes
	build, helper string
	created       []string
}

func newDocker(conf config.Config, job *Job) (*dockerExec, error) {
	c, err := docker.New(conf.DockerHost)
	return dockerWith(conf, job, c), err
}

func dockerWith(conf config.Config, job *Job, c *docker.Client) *dockerExec {
	return &dockerExec{conf: conf, job: job, c: c, prefix: fmt.Sprintf("gitness-runner-%s-job-%d", job.RunnerID, job.ID)}
}

func (d *dockerExec) windows() bool { return d.conf.Executor == "docker-windows" }

// helperCache is where the helper sees the caches.
func (d *dockerExec) helperCache() string {
	if d.windows() {
		return "C:/cache"
	}
	return "/cache"
}

func (d *dockerExec) printf(format string, args ...any) {
	fmt.Fprintf(d.job.Log, format+"\n", args...)
}

func (d *dockerExec) Prepare(ctx context.Context) error {
	d.Cleanup(ctx) // of the previous attempt
	image := d.job.Vars.Expand(d.job.Image.Name)
	if image == "" {
		image = d.conf.Image
	}
	d.printf("Using Docker executor with image %s ...", image)
	if err := allowed("image", image, d.conf.Image, d.conf.AllowedImages); err != nil {
		return err
	}
	switch d.conf.Network {
	case "host", "none", "bridge":
	default:
		d.network = d.prefix
		network := docker.M{"Name": d.network, "Labels": d.labels()}
		if d.windows() {
			network["Driver"] = "nat"
		}
		if err := d.c.Call(ctx, "POST", "/networks/create", network, nil); err != nil {
			d.network = ""
			return fmt.Errorf("network of the job: %w", err)
		}
	}
	if err := d.pull(ctx, d.conf.HelperImage, "", []string{"if-not-present"}); err != nil {
		return fmt.Errorf("helper image: %w", err)
	}
	root := "0"
	if d.windows() {
		root = "ContainerAdministrator"
	}
	var err error
	d.helper, err = d.create(ctx, "helper", docker.M{"Image": d.conf.HelperImage, "Entrypoint": []string{"gitness-runner", "helper"}, "User": root}, nil, d.cacheVolume()+":"+d.helperCache())
	if err != nil {
		return err
	}
	if err := d.services(ctx); err != nil {
		return err
	}
	policies, err := pullPolicies(d.job.Image.PullPolicy, d.conf.PullPolicy, d.conf.AllowedPullPolicies)
	if err != nil {
		return err
	}
	opts := d.job.Image.ExecutorOpts.Docker
	if err := d.pull(ctx, image, opts.Platform, policies); err != nil {
		return err
	}
	conf := docker.M{"Image": image, "Cmd": shellCommand(d.conf), "Env": d.job.Vars.Env(), "User": userOf(opts.User), "Hostname": d.hostname()}
	if len(d.job.Image.Entrypoint) > 0 {
		conf["Entrypoint"] = d.job.Vars.ExpandList(d.job.Image.Entrypoint)
	}
	d.build, err = d.createOn(ctx, "build", opts.Platform, conf, []string{"build"})
	return err
}

func (d *dockerExec) hostname() string {
	name := fmt.Sprintf("runner-%s-project-%d-concurrent-%d", strings.ToLower(d.job.RunnerID), d.job.JobInfo.ProjectID, d.job.Slot)
	return strings.Trim(strings.ReplaceAll(name[:min(63, len(name))], "_", "-"), "-")
}

func (d *dockerExec) labels() map[string]string {
	return map[string]string{label: d.job.SystemID, "gitness.job": strconv.FormatInt(d.job.ID, 10), "gitness.project": strconv.FormatInt(d.job.JobInfo.ProjectID, 10)}
}

// volume is a volume kept for the next jobs of the project.
func (d *dockerExec) volume(dir string) string {
	sum := sha256.Sum256([]byte(dir))
	return fmt.Sprintf("gitness-runner-%s-project-%d-concurrent-%d-%x", d.job.RunnerID, d.job.JobInfo.ProjectID, d.job.Slot, sum[:6])
}

func (d *dockerExec) cacheVolume() string {
	if d.conf.CacheDir != "" {
		return d.conf.CacheDir
	}
	return "gitness-runner-cache"
}

func (d *dockerExec) binds() []string {
	out := []string{d.volume(d.conf.BuildsDir) + ":" + d.conf.BuildsDir}
	for _, v := range d.conf.Volumes {
		if !strings.Contains(strings.TrimPrefix(strings.ToUpper(v), "C:"), ":") {
			v = d.volume(v) + ":" + v
		}
		out = append(out, v)
	}
	return out
}

func (d *dockerExec) create(ctx context.Context, name string, conf docker.M, aliases []string, binds ...string) (string, error) {
	return d.createOn(ctx, name, "", conf, aliases, binds...)
}

func (d *dockerExec) createOn(ctx context.Context, name, platform string, conf docker.M, aliases []string, binds ...string) (string, error) {
	host := docker.M{
		"Binds":      append(d.binds(), binds...),
		"Privileged": d.conf.Privileged && name != "helper",
		"ExtraHosts": d.conf.ExtraHosts,
	}
	if name != "helper" {
		host["Memory"], host["NanoCpus"] = d.conf.Memory, int64(d.conf.CPUs*1e9)
	}
	if name == "build" || name == "helper" {
		conf["AttachStdin"], conf["AttachStdout"], conf["AttachStderr"] = true, true, true
		conf["OpenStdin"], conf["StdinOnce"] = true, true
		host["LogConfig"] = docker.M{"Type": "none"} // the output is read as it comes
	}
	if d.network != "" {
		host["NetworkMode"] = d.network
		conf["NetworkingConfig"] = docker.M{"EndpointsConfig": docker.M{d.network: docker.M{"Aliases": aliases}}}
	} else {
		host["NetworkMode"] = d.conf.Network
		for _, a := range aliases {
			if d.conf.Network == "host" {
				host["ExtraHosts"] = append(slices.Clone(d.conf.ExtraHosts), a+":127.0.0.1")
			}
		}
	}
	if name != "helper" {
		host = merge(host, d.conf.HostConfig)
	}
	conf["HostConfig"], conf["Labels"] = host, d.labels()
	id, err := d.c.Create(ctx, d.prefix+"-"+name, platform, conf)
	if err != nil {
		return "", err
	}
	d.created = append(d.created, id)
	if d.network != "" && d.conf.Network != "" {
		if err := d.c.Call(ctx, "POST", "/networks/"+url.PathEscape(d.conf.Network)+"/connect", docker.M{"Container": id}, nil); err != nil {
			return "", err
		}
	}
	return id, nil
}

func (d *dockerExec) pull(ctx context.Context, image, platform string, policies []string) error {
	var errs []error
	for _, policy := range policies {
		local, err := d.c.Image(ctx, image)
		if err != nil && !docker.NotFound(err) {
			return err
		}
		if err != nil && policy == "never" {
			errs = append(errs, fmt.Errorf("image %s isn't here and the pull policy is never", image))
			continue
		}
		if err != nil || policy == "always" {
			d.printf("Pulling docker image %s ...", image)
			if err = d.c.Pull(ctx, image, platform, registryAuth(d.job.Job, d.job.Vars, image)); err != nil {
				errs = append(errs, fmt.Errorf("pulling %s with policy %q: %w", image, policy, err))
				continue
			}
			if local, err = d.c.Image(ctx, image); err != nil {
				return err
			}
		}
		if image != d.conf.HelperImage {
			d.printf("Using docker image %s for %s with digest %s ...", local.ID, image, strings.Join(local.RepoDigests, " "))
		}
		return nil
	}
	return errors.Join(errs...)
}

// services starts the services and waits for the first port of each one.
func (d *dockerExec) services(ctx context.Context) error {
	var addresses []string
	names := map[string]string{} // address -> container
	for i, s := range d.job.Services {
		image := d.job.Vars.Expand(s.Name)
		d.printf("Starting service %s ...", image)
		if err := allowed("service", image, "", d.conf.AllowedServices); err != nil {
			return err
		}
		policies, err := pullPolicies(s.PullPolicy, d.conf.PullPolicy, d.conf.AllowedPullPolicies)
		if err != nil {
			return err
		}
		opts := s.ExecutorOpts.Docker
		if err := d.pull(ctx, image, opts.Platform, policies); err != nil {
			return fmt.Errorf("service %s: %w", image, err)
		}
		set := vars.Set{List: append(slices.Clone(d.job.Vars.List), s.Variables...), TmpDir: d.job.Vars.TmpDir}.ExpandAll()
		conf := docker.M{"Image": image, "Env": set.Env(), "User": userOf(opts.User)}
		if len(s.Entrypoint) > 0 {
			conf["Entrypoint"] = s.Entrypoint
		}
		if len(s.Command) > 0 {
			conf["Cmd"] = s.Command
		}
		hosts := aliases(s, image)
		id, err := d.createOn(ctx, fmt.Sprintf("service-%d", i), opts.Platform, conf, hosts)
		if err == nil {
			err = d.c.Start(ctx, id)
		}
		if err != nil {
			return fmt.Errorf("service %s: %w", image, err)
		}
		if port := d.port(ctx, image, set); port > 0 {
			host := hosts[0]
			if d.network == "" {
				host = "127.0.0.1"
			}
			address := fmt.Sprintf("%s:%d", host, port)
			addresses, names[address] = append(addresses, address), id
		}
	}
	if len(addresses) == 0 || d.conf.ServicesTimeout <= 0 {
		return nil
	}
	d.printf("Waiting for services to be up and running (timeout %d seconds)...", int(d.conf.ServicesTimeout.Seconds()))
	err := d.Helper(ctx, helper.Spec{Stage: helper.WaitServices, Addresses: addresses, Timeout: d.conf.ServicesTimeout})
	if _, late := err.(ExitError); !late {
		return err
	}
	for address, id := range names {
		d.printf("\n*** Last lines of the service at %s:", address)
		_ = d.c.Logs(ctx, id, d.job.Log)
	}
	d.printf("*** The job goes on, a service may not be ready.\n")
	return nil
}

// port is HEALTHCHECK_TCP_PORT, or the lowest port that the image exposes.
func (d *dockerExec) port(ctx context.Context, image string, set vars.Set) int {
	if p, err := strconv.Atoi(set.Get("HEALTHCHECK_TCP_PORT")); err == nil {
		return p
	}
	img, _ := d.c.Image(ctx, image)
	lowest := 0
	for p := range img.Config.ExposedPorts {
		number, proto, _ := strings.Cut(p, "/")
		if n, err := strconv.Atoi(number); err == nil && proto != "udp" && (lowest == 0 || n < lowest) {
			lowest = n
		}
	}
	return lowest
}

func (d *dockerExec) run(ctx context.Context, id, stdin string, out io.Writer) error {
	code, err := d.c.Run(ctx, id, stdin, out)
	if err == nil && code != 0 {
		return ExitError{code}
	}
	return err
}

func (d *dockerExec) Helper(ctx context.Context, spec helper.Spec) error {
	spec.CacheDir = d.helperCache()
	b, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	return d.run(ctx, d.helper, string(b), d.job.Log)
}

func (d *dockerExec) Script(ctx context.Context, _, script string) error {
	return d.run(ctx, d.build, script, d.job.Log)
}

func (d *dockerExec) Cleanup(ctx context.Context) {
	for _, id := range slices.Backward(d.created) {
		_ = d.c.Remove(ctx, id)
	}
	d.created = nil
	if d.network != "" {
		_ = d.c.Call(ctx, "DELETE", "/networks/"+d.network, nil, nil)
	}
}

// RemoveLeftovers removes the containers and the networks of a runner that was killed.
func RemoveLeftovers(ctx context.Context, conf config.Config, systemID string) error {
	c, err := docker.New(conf.DockerHost)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	filter, _ := json.Marshal(map[string][]string{"label": {label + "=" + systemID}})
	query := "filters=" + url.QueryEscape(string(filter))
	var list []struct{ ID string }
	if err := c.Call(ctx, "GET", "/containers/json?all=1&"+query, nil, &list); err != nil {
		return err
	}
	for _, x := range list {
		_ = c.Remove(ctx, x.ID)
	}
	if err := c.Call(ctx, "GET", "/networks?"+query, nil, &list); err != nil {
		return err
	}
	for _, x := range list {
		_ = c.Call(ctx, "DELETE", "/networks/"+x.ID, nil, nil)
	}
	return nil
}
