package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"gitness-runner/internal/client"
	"gitness-runner/internal/config"
	"gitness-runner/internal/helper"
	"gitness-runner/internal/kube"
	"gitness-runner/internal/vars"
)

// kubeExec runs a job in a pod: a container for the scripts, one for the helper and one for each service.
type kubeExec struct {
	conf   config.Config
	job    *Job
	c      *kube.Client
	name   string
	pod    bool // created
	secret bool
	checks []string // addresses of the services to wait for
}

const pause = "while true; do sleep 3600 & wait; done"

func newKube(conf config.Config, job *Job) (Executor, error) {
	c, err := kube.New(conf.Kube)
	if err != nil {
		return nil, err
	}
	if c.Namespace, err = overwrite(job.Vars, "KUBERNETES_NAMESPACE_OVERWRITE", c.Namespace, conf.Kube.NamespaceAllowed); err != nil {
		return nil, err
	}
	if conf.Kube.ServiceAccount, err = overwrite(job.Vars, "KUBERNETES_SERVICE_ACCOUNT_OVERWRITE", conf.Kube.ServiceAccount, conf.Kube.ServiceAccountAllowed); err != nil {
		return nil, err
	}
	conf.Kube.NodeSelector = maps.Clone(conf.Kube.NodeSelector)
	for _, v := range job.Vars.List {
		if strings.HasPrefix(v.Key, "KUBERNETES_NODE_SELECTOR_") {
			pair, err := overwrite(job.Vars, v.Key, "", conf.Kube.NodeSelectorAllowed)
			if err != nil {
				return nil, err
			}
			if key, value, ok := strings.Cut(pair, "="); ok {
				conf.Kube.NodeSelector[key] = value
			}
		}
	}
	name := strings.ToLower(strings.ReplaceAll(fmt.Sprintf("gitness-runner-%s-job-%d", job.RunnerID, job.ID), "_", "-"))
	return &kubeExec{conf: conf, job: job, c: c, name: name}, nil
}

// overwrite is what a variable of the job asks for, when the runner allows it.
func overwrite(set vars.Set, key, value, pattern string) (string, error) {
	asked := set.Get(key)
	if asked == "" || asked == value {
		return value, nil
	}
	if pattern == "" {
		return "", fmt.Errorf("the runner doesn't allow the variable %s", key)
	}
	if re, err := regexp.Compile("^(?:" + pattern + ")$"); err != nil || !re.MatchString(asked) {
		return "", fmt.Errorf("the runner only allows %s in the variable %s", pattern, key)
	}
	return asked, nil
}

// quantity reads a size or a number of processors, as Kubernetes writes them.
func quantity(s string) (float64, error) {
	i := strings.LastIndexAny(s, "0123456789.") + 1
	unit, ok := map[string]float64{"": 1, "m": 1e-3, "k": 1e3, "M": 1e6, "G": 1e9, "T": 1e12, "Ki": 1 << 10, "Mi": 1 << 20, "Gi": 1 << 30, "Ti": 1 << 40}[s[i:]]
	n, err := strconv.ParseFloat(s[:i], 64)
	if err != nil || !ok {
		return 0, fmt.Errorf("%q isn't a quantity", s)
	}
	return n * unit, nil
}

// resources is the requests and the limits of a kind of container: "", "SERVICE_" or "HELPER_".
func (k *kubeExec) resources(of string) (kube.M, error) {
	out := map[string]map[string]string{"requests": {}, "limits": {}}
	for _, what := range []string{"CPU", "MEMORY", "EPHEMERAL_STORAGE"} {
		for kind, list := range map[string]string{"_REQUEST": "requests", "_LIMIT": "limits"} {
			name := of + what + kind
			r := k.conf.Kube.Resources[name]
			value := r.Value
			if value == "" && of != "HELPER_" && kind == "_LIMIT" {
				switch {
				case what == "MEMORY" && k.conf.Memory > 0:
					value = strconv.FormatInt(k.conf.Memory, 10)
				case what == "CPU" && k.conf.CPUs > 0:
					value = strconv.FormatFloat(k.conf.CPUs, 'f', 3, 64)
				}
			}
			if asked := k.job.Vars.Get("KUBERNETES_" + name); asked != "" && asked != value {
				if r.Max == "" {
					return nil, fmt.Errorf("the runner doesn't allow the variable KUBERNETES_%s", name)
				}
				most, err := quantity(r.Max)
				if err != nil {
					return nil, err
				}
				if n, err := quantity(asked); err != nil || n > most {
					return nil, errors.Join(err, fmt.Errorf("KUBERNETES_%s: the runner allows %s at most, not %s", name, r.Max, asked))
				}
				value = asked
			}
			if value != "" {
				out[list][strings.ReplaceAll(strings.ToLower(what), "_", "-")] = value
			}
		}
	}
	return kube.M{"requests": out["requests"], "limits": out["limits"]}, nil
}

func (k *kubeExec) printf(format string, args ...any) { fmt.Fprintf(k.job.Log, format+"\n", args...) }

func (k *kubeExec) Prepare(ctx context.Context) error {
	k.Cleanup(ctx) // of the previous attempt
	image := k.job.Vars.Expand(k.job.Image.Name)
	if image == "" {
		image = k.conf.Image
	}
	if err := allowed("image", image, k.conf.Image, k.conf.AllowedImages); err != nil {
		return err
	}
	k.printf("Using Kubernetes namespace: %s\nUsing Kubernetes executor with image %s ...", k.c.Namespace, image)
	if auths := registryAuths(k.job.Job, k.job.Vars); len(auths) > 0 {
		if hub, ok := auths["docker.io"]; ok { // the name that Kubernetes looks for
			auths["https://index.docker.io/v1/"] = hub
		}
		b, _ := json.Marshal(map[string]any{"auths": auths})
		secret := kube.M{"metadata": k.metadata(), "type": "kubernetes.io/dockerconfigjson", "stringData": kube.M{".dockerconfigjson": string(b)}}
		if err := k.c.Call(ctx, "POST", "/secrets", secret, nil); err != nil {
			return err
		}
		k.secret = true
	}
	pod, err := k.manifest(image)
	if err != nil {
		return err
	}
	if err := k.c.Call(ctx, "POST", "/pods", pod, nil); err != nil {
		return err
	}
	k.pod = true
	if err := k.wait(ctx); err != nil {
		return err
	}
	return k.waitServices(ctx)
}

func (k *kubeExec) metadata() kube.M {
	labels := maps.Clone(k.conf.Kube.Labels)
	labels[label], labels["gitness.job"], labels["gitness.project"] = k.job.SystemID, strconv.FormatInt(k.job.ID, 10), strconv.FormatInt(k.job.JobInfo.ProjectID, 10)
	return kube.M{"name": k.name, "labels": labels, "annotations": k.conf.Kube.Annotations}
}

func (k *kubeExec) manifest(image string) (kube.M, error) {
	volumes := []kube.M{{"name": "builds", "emptyDir": kube.M{}}, {"name": "cache", "emptyDir": kube.M{}}}
	if claim := k.conf.Kube.CacheClaim; claim != "" {
		volumes[1] = kube.M{"name": "cache", "persistentVolumeClaim": kube.M{"claimName": claim}}
	} else if k.conf.CacheDir != "" {
		volumes[1] = kube.M{"name": "cache", "hostPath": kube.M{"path": k.conf.CacheDir, "type": "DirectoryOrCreate"}}
	}
	mounts := []kube.M{{"name": "builds", "mountPath": k.conf.BuildsDir}}
	for i, v := range k.conf.Volumes { // /dir, or /host/dir:/dir[:ro]
		name, parts := fmt.Sprintf("volume-%d", i), strings.Split(v, ":")
		volume, mount := kube.M{"name": name, "emptyDir": kube.M{}}, kube.M{"name": name, "mountPath": parts[0]}
		if len(parts) > 1 {
			volume = kube.M{"name": name, "hostPath": kube.M{"path": parts[0]}}
			mount["mountPath"], mount["readOnly"] = parts[1], len(parts) > 2 && parts[2] == "ro"
		}
		volumes, mounts = append(volumes, volume), append(mounts, mount)
	}

	policy, err := k.pullPolicy(k.job.Image.PullPolicy)
	if err != nil {
		return nil, err
	}
	var resources [3]kube.M
	for i, of := range []string{"", "HELPER_", "SERVICE_"} {
		if resources[i], err = k.resources(of); err != nil {
			return nil, err
		}
	}
	containers := []kube.M{
		k.container("build", image, policy, k.job.Vars, mounts, k.job.Image.ExecutorOpts, resources[0]),
		{"name": "helper", "image": k.conf.HelperImage, "imagePullPolicy": "IfNotPresent", "command": []string{"sh", "-c", pause},
			"volumeMounts": append(slices.Clone(mounts), kube.M{"name": "cache", "mountPath": "/cache"}), "securityContext": kube.M{"runAsUser": 0}, "resources": resources[1]},
	}
	containers[0]["command"] = []string{"sh", "-c", pause}

	var hosts []string
	for i, s := range k.job.Services {
		name := k.job.Vars.Expand(s.Name)
		k.printf("Adding service %s ...", name)
		if err := allowed("service", name, "", k.conf.AllowedServices); err != nil {
			return nil, err
		}
		if policy, err = k.pullPolicy(s.PullPolicy); err != nil {
			return nil, err
		}
		set := vars.Set{List: append(slices.Clone(k.job.Vars.List), s.Variables...), TmpDir: k.job.Vars.TmpDir}.ExpandAll()
		c := k.container(fmt.Sprintf("service-%d", i), name, policy, set, mounts, s.ExecutorOpts, resources[2])
		if entrypoint := slices.DeleteFunc(slices.Clone(s.Entrypoint), func(e string) bool { return e == "" }); len(entrypoint) > 0 {
			c["command"] = escapeAll(entrypoint)
		}
		if len(s.Command) > 0 {
			c["args"] = escapeAll(s.Command)
		}
		containers = append(containers, c)
		for _, a := range aliases(s, name) {
			if dnsName.MatchString(a) {
				hosts = append(hosts, a)
			}
		}
		if port := set.Get("HEALTHCHECK_TCP_PORT"); port != "" {
			k.checks = append(k.checks, "127.0.0.1:"+port)
		}
	}
	spec := kube.M{"restartPolicy": "Never", "containers": containers, "volumes": volumes, "nodeSelector": k.conf.Kube.NodeSelector,
		// The pod ends even if the runner is killed.
		"activeDeadlineSeconds": max(k.job.RunnerInfo.Timeout, 3600) + 3600, "terminationGracePeriodSeconds": 0}
	if len(hosts) > 0 {
		spec["hostAliases"] = []kube.M{{"ip": "127.0.0.1", "hostnames": hosts}}
	}
	secrets := []kube.M{}
	for _, name := range k.conf.Kube.PullSecrets {
		secrets = append(secrets, kube.M{"name": name})
	}
	if k.secret {
		secrets = append(secrets, kube.M{"name": k.name})
	}
	spec["imagePullSecrets"], spec["tolerations"] = secrets, k.conf.Kube.Tolerations
	for key, value := range map[string]string{"runtimeClassName": k.conf.Kube.RuntimeClass, "priorityClassName": k.conf.Kube.PriorityClass, "serviceAccountName": k.conf.Kube.ServiceAccount} {
		if value != "" {
			spec[key] = value
		}
	}
	if k.conf.Kube.ServiceAccount == "" {
		spec["automountServiceAccountToken"] = false
	}
	return kube.M{"metadata": k.metadata(), "spec": merge(spec, k.conf.Kube.PodSpec)}, nil
}

var dnsName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)

// escape keeps Kubernetes from replacing $(NAME).
func escape(s string) string { return strings.ReplaceAll(s, "$(", "$$(") }

func escapeAll(list []string) []string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = escape(s)
	}
	return out
}

func (k *kubeExec) container(name, image, policy string, set vars.Set, mounts []kube.M, opts client.ExecutorOpts, resources kube.M) kube.M {
	env := []kube.M{}
	for _, kv := range set.Env() {
		key, value, _ := strings.Cut(kv, "=")
		env = append(env, kube.M{"name": key, "value": escape(value)})
	}
	security := kube.M{"privileged": k.conf.Privileged}
	uid, gid, _ := strings.Cut(userOf(opts.Kubernetes.User), ":")
	if n, err := strconv.Atoi(uid); err == nil {
		security["runAsUser"] = n
	}
	if n, err := strconv.Atoi(gid); err == nil {
		security["runAsGroup"] = n
	}
	return kube.M{"name": name, "image": image, "imagePullPolicy": policy, "env": env, "volumeMounts": mounts,
		"securityContext": security, "resources": resources}
}

// pullPolicy is the first allowed policy, as Kubernetes calls it.
func (k *kubeExec) pullPolicy(asked []string) (string, error) {
	list, err := pullPolicies(asked, k.conf.PullPolicy, k.conf.AllowedPullPolicies)
	if err != nil || len(list) == 0 {
		return "IfNotPresent", err
	}
	switch list[0] {
	case "always":
		return "Always", nil
	case "never":
		return "Never", nil
	}
	return "IfNotPresent", nil
}

type podStatus struct {
	Status struct {
		Phase, Message    string
		ContainerStatuses []struct {
			Name, Image string
			State       struct {
				Running    *struct{}
				Waiting    *struct{ Reason, Message string }
				Terminated *struct {
					Reason   string
					ExitCode int
				}
			}
		}
	}
}

// wait waits for the containers of the pod to run.
func (k *kubeExec) wait(ctx context.Context) error {
	limit := time.Now().Add(k.conf.Kube.PodTimeout)
	last := ""
	for {
		var pod podStatus
		if err := k.c.Call(ctx, "GET", "/pods/"+k.name, nil, &pod); err != nil {
			return err
		}
		running, state := 0, "Pending"
		for _, c := range pod.Status.ContainerStatuses {
			switch {
			case c.State.Running != nil:
				running++
			case c.State.Terminated != nil && !strings.HasPrefix(c.Name, "service-"):
				return fmt.Errorf("container %s stopped: %s, exit code %d", c.Name, c.State.Terminated.Reason, c.State.Terminated.ExitCode)
			case c.State.Terminated != nil:
				running++ // the job goes on without it, as with docker
			case c.State.Waiting != nil:
				state = c.State.Waiting.Reason
				switch state {
				case "ErrImagePull", "ImagePullBackOff", "InvalidImageName", "ErrImageNeverPull", "CreateContainerError", "CreateContainerConfigError":
					return fmt.Errorf("image %s: %s %s", c.Image, state, c.State.Waiting.Message)
				}
			}
		}
		if n := len(pod.Status.ContainerStatuses); n > 0 && running == n {
			k.printf("Running on pod %s", k.name)
			return nil
		}
		if pod.Status.Phase == "Failed" {
			return fmt.Errorf("the pod failed: %s", pod.Status.Message)
		}
		if state != last {
			k.printf("Waiting for pod %s/%s to be running, status is %s", k.c.Namespace, k.name, state)
			last = state
		}
		if time.Now().After(limit) {
			return fmt.Errorf("the pod isn't running after %s (%s)", k.conf.Kube.PodTimeout, state)
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(time.Second):
		}
	}
}

func (k *kubeExec) waitServices(ctx context.Context) error {
	if len(k.checks) == 0 || k.conf.ServicesTimeout <= 0 {
		return nil
	}
	k.printf("Waiting for services to be up and running (timeout %d seconds)...", int(k.conf.ServicesTimeout.Seconds()))
	err := k.Helper(ctx, helper.Spec{Stage: helper.WaitServices, Addresses: k.checks, Timeout: k.conf.ServicesTimeout})
	if _, late := err.(ExitError); !late {
		return err
	}
	for i := range k.job.Services {
		k.printf("\n*** Last lines of the service %d:", i)
		_ = k.c.Call(ctx, "GET", fmt.Sprintf("/pods/%s/log?tailLines=50&container=service-%d", k.name, i), nil, k.job.Log)
	}
	k.printf("*** The job goes on, a service may not be ready.\n")
	return nil
}

func (k *kubeExec) exec(ctx context.Context, container string, command []string, stdin string) error {
	code, err := k.c.Exec(ctx, k.name, container, command, stdin, k.job.Log)
	if ctx.Err() != nil {
		// The end of the connection doesn't stop the command, and after_script may come next.
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		_, _ = k.c.Exec(stop, k.name, container, []string{"sh", "-c", "kill -TERM -1; sleep 2; kill -KILL -1"}, "", discard{})
		return context.Cause(ctx)
	}
	if err == nil && code != 0 {
		return ExitError{code}
	}
	return err
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

func (k *kubeExec) Helper(ctx context.Context, spec helper.Spec) error {
	spec.CacheDir = "/cache"
	b, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	return k.exec(ctx, "helper", []string{"gitness-runner", "helper"}, string(b))
}

func (k *kubeExec) Script(ctx context.Context, _, script string) error {
	return k.exec(ctx, "build", shellCommand(k.conf), script)
}

func (k *kubeExec) Cleanup(ctx context.Context) {
	remove := func(path string) {
		_ = k.c.Call(ctx, "DELETE", path+"?gracePeriodSeconds=0", nil, nil)
	}
	if k.pod {
		remove("/pods/" + k.name)
		for range 30 { // its name is free for another attempt when it's gone
			var e *kube.Error
			if err := k.c.Call(ctx, "GET", "/pods/"+k.name, nil, nil); errors.As(err, &e) && e.Code == 404 || ctx.Err() != nil {
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
	}
	if k.secret {
		remove("/secrets/" + k.name)
	}
	k.pod, k.secret, k.checks = false, false, nil
}
