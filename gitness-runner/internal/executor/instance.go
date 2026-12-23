package executor

import (
	"context"
	"net"

	"gitness-runner/internal/autoscale"
	"gitness-runner/internal/config"
	"gitness-runner/internal/docker"
	"gitness-runner/internal/remote"
)

// instance runs a job on a machine created on demand.
type instance struct {
	machine
	pool *autoscale.Pool
	on   *autoscale.Instance
}

func (i *instance) Prepare(ctx context.Context) error {
	i.Cleanup(ctx)
	i.job.printf("Waiting for an instance...")
	var err error
	if i.on, err = i.pool.Acquire(ctx); err != nil {
		return err
	}
	i.job.printf("Using the instance %s (%s)", i.on.Name, i.on.Address)
	if err := i.connect(ctx, i.on.Address, i.conf.SSH.Port); err != nil {
		i.pool.Broken(i.on)
		return err
	}
	return nil
}

func (i *instance) Cleanup(ctx context.Context) {
	i.leave(ctx)
	if i.on != nil {
		i.pool.Release(i.on)
		i.on = nil
	}
}

// dockerInstance runs a job in the containers of a machine created on demand: its Docker is reached over SSH.
type dockerInstance struct {
	conf config.Config
	job  *Job
	pool *autoscale.Pool
	on   *autoscale.Instance
	c    *remote.Client
	*dockerExec
}

func (d *dockerInstance) Prepare(ctx context.Context) error {
	d.Cleanup(ctx)
	d.job.printf("Waiting for an instance...")
	var err error
	if d.on, err = d.pool.Acquire(ctx); err != nil {
		return err
	}
	d.job.printf("Using the instance %s (%s)", d.on.Name, d.on.Address)
	if d.c, err = remote.Dial(ctx, d.conf.SSH, d.on.Address, d.conf.SSH.Port, false); err != nil {
		d.pool.Broken(d.on)
		return err
	}
	client := docker.Over(func(ctx context.Context) (net.Conn, error) { return d.c.Dial(ctx, "unix", "/var/run/docker.sock") })
	d.dockerExec = dockerWith(d.conf, d.job, client)
	return d.dockerExec.Prepare(ctx)
}

func (d *dockerInstance) Cleanup(ctx context.Context) {
	if d.dockerExec != nil {
		d.dockerExec.Cleanup(ctx)
		d.dockerExec = nil
	}
	if d.c != nil {
		d.c.Close()
		d.c = nil
	}
	if d.on != nil {
		d.pool.Release(d.on)
		d.on = nil
	}
}
