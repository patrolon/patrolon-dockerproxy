package proxy

import (
	"strconv"
	"strings"
)

// Responses are decoded into these types and re-encoded, so any field that is
// not listed here (Env, Cmd, Args, Entrypoint, Path, Command, healthcheck
// output, log options, mount sources, ...) never leaves the proxy.

type port struct {
	IP          string `json:"IP,omitempty"`
	PrivatePort int    `json:"PrivatePort"`
	PublicPort  int    `json:"PublicPort,omitempty"`
	Type        string `json:"Type"`
}

type portBinding struct {
	HostIP   string `json:"HostIp"`
	HostPort string `json:"HostPort"`
}

type network struct {
	IPAddress         string `json:"IPAddress"`
	GlobalIPv6Address string `json:"GlobalIPv6Address,omitempty"`
}

type mount struct {
	Type        string `json:"Type"`
	Name        string `json:"Name,omitempty"`
	Destination string `json:"Destination"`
	RW          bool   `json:"RW"`
}

type listItem struct {
	ID         string            `json:"Id"`
	Names      []string          `json:"Names"`
	Image      string            `json:"Image"`
	ImageID    string            `json:"ImageID"`
	Created    int64             `json:"Created"`
	State      string            `json:"State"`
	Status     string            `json:"Status"`
	Ports      []port            `json:"Ports"`
	Labels     map[string]string `json:"Labels"`
	HostConfig struct {
		NetworkMode string `json:"NetworkMode"`
	} `json:"HostConfig"`
	NetworkSettings struct {
		Networks map[string]network `json:"Networks"`
	} `json:"NetworkSettings"`
	Mounts []mount `json:"Mounts"`
}

type health struct {
	Status        string `json:"Status"`
	FailingStreak int    `json:"FailingStreak"`
}

type state struct {
	Status     string  `json:"Status"`
	Running    bool    `json:"Running"`
	Paused     bool    `json:"Paused"`
	Restarting bool    `json:"Restarting"`
	OOMKilled  bool    `json:"OOMKilled"`
	Dead       bool    `json:"Dead"`
	ExitCode   int     `json:"ExitCode"`
	StartedAt  string  `json:"StartedAt"`
	FinishedAt string  `json:"FinishedAt"`
	Health     *health `json:"Health,omitempty"`
}

type inspect struct {
	ID           string `json:"Id"`
	Name         string `json:"Name"`
	Created      string `json:"Created"`
	Image        string `json:"Image"`
	Platform     string `json:"Platform,omitempty"`
	RestartCount int    `json:"RestartCount"`
	State        state  `json:"State"`
	Config       struct {
		Image  string            `json:"Image"`
		Tty    bool              `json:"Tty"`
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	HostConfig struct {
		NetworkMode   string `json:"NetworkMode"`
		Memory        int64  `json:"Memory"`
		NanoCPUs      int64  `json:"NanoCpus"`
		RestartPolicy struct {
			Name              string `json:"Name"`
			MaximumRetryCount int    `json:"MaximumRetryCount"`
		} `json:"RestartPolicy"`
	} `json:"HostConfig"`
	NetworkSettings struct {
		Ports    map[string][]portBinding `json:"Ports"`
		Networks map[string]network       `json:"Networks"`
	} `json:"NetworkSettings"`
	Mounts []mount `json:"Mounts"`
}

// info omits daemon labels, proxy URLs, registry and swarm configuration,
// which can hold credentials.
type info struct {
	ID                string `json:"ID"`
	Name              string `json:"Name"`
	ServerVersion     string `json:"ServerVersion"`
	OperatingSystem   string `json:"OperatingSystem"`
	OSType            string `json:"OSType"`
	OSVersion         string `json:"OSVersion"`
	Architecture      string `json:"Architecture"`
	KernelVersion     string `json:"KernelVersion"`
	NCPU              int    `json:"NCPU"`
	MemTotal          int64  `json:"MemTotal"`
	Containers        *int   `json:"Containers,omitempty"`
	ContainersRunning *int   `json:"ContainersRunning,omitempty"`
	ContainersPaused  *int   `json:"ContainersPaused,omitempty"`
	ContainersStopped *int   `json:"ContainersStopped,omitempty"`
	Images            int    `json:"Images"`
}

type actor struct {
	ID         string            `json:"ID"`
	Attributes map[string]string `json:"Attributes"`
}

type event struct {
	Type     string `json:"Type"`
	Action   string `json:"Action"`
	Actor    actor  `json:"Actor"`
	Status   string `json:"status,omitempty"`
	ID       string `json:"id,omitempty"`
	From     string `json:"from,omitempty"`
	Scope    string `json:"scope,omitempty"`
	Time     int64  `json:"time"`
	TimeNano int64  `json:"timeNano"`
}

// labelFilter is a list of exact label keys, or prefixes ending in "*".
type labelFilter []string

func (f labelFilter) allows(key string) bool {
	for _, pattern := range f {
		if prefix, ok := strings.CutSuffix(pattern, "*"); ok {
			if strings.HasPrefix(key, prefix) {
				return true
			}
		} else if key == pattern {
			return true
		}
	}
	return false
}

func (f labelFilter) apply(labels map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range labels {
		if f.allows(k) {
			out[k] = v
		}
	}
	return out
}

// attributes filters an event actor. Docker merges the container or image
// labels into these, so a key is exempt from the label allow list only when the
// daemon itself sets it, and thereby overwrites a label of the same name, for
// this type and action.
func (f labelFilter) attributes(typ, action string, in map[string]string) map[string]string {
	out := f.apply(in)
	keep := func(key string, valid func(string) bool) {
		if v, ok := in[key]; ok && (valid == nil || valid(v)) {
			out[key] = v
		}
	}
	number := func(v string) bool {
		_, err := strconv.Atoi(v)
		return err == nil
	}
	keep("name", nil)
	switch typ {
	case "container":
		keep("image", nil)
		switch action {
		case "die", "exec_die":
			keep("exitCode", number)
		case "kill":
			keep("signal", number)
		}
	case "network":
		if action == "connect" || action == "disconnect" {
			keep("container", nil)
		}
	}
	return out
}

// action removes the command from "exec_create: <cmd>" style actions.
func action(s string) string {
	name, detail, found := strings.Cut(s, ":")
	if !found {
		return s
	}
	if name == "health_status" {
		switch d := strings.TrimSpace(detail); d {
		case "healthy", "unhealthy", "starting", "running":
			return name + ": " + d
		}
	}
	return name
}

func (f labelFilter) event(e event) event {
	e.Action = action(e.Action)
	e.Status = action(e.Status)
	e.Actor.Attributes = f.attributes(e.Type, e.Action, e.Actor.Attributes)
	return e
}
