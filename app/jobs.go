package main

import (
	"context"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Buttons run their fixed command in the background as a "job"; the page
// asks for the output until it's finished. One job per connector at a time.

const maxJobOutput = 64 << 10

type Job struct {
	mu        sync.Mutex
	ID        string
	Connector string
	Action    string
	Label     string
	Started   time.Time
	Finished  time.Time
	Running   bool
	ExitCode  int
	Error     string
	out       []byte
	redact    redactor
}

type JobView struct {
	ID        string `json:"id"`
	Connector string `json:"connector"`
	Action    string `json:"action"`
	Label     string `json:"label"`
	Running   bool   `json:"running"`
	ExitCode  int    `json:"exit_code"`
	Error     string `json:"error,omitempty"`
	Output    string `json:"output"`
	Seconds   int    `json:"seconds"`
}

func (j *Job) Write(b []byte) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()

	j.out = append(j.out, b...)
	if len(j.out) > maxJobOutput { // keep the end
		j.out = append([]byte("…\n"), j.out[len(j.out)-maxJobOutput:]...)
	}

	return len(b), nil
}

func (j *Job) view() JobView {
	j.mu.Lock()
	defer j.mu.Unlock()

	end := j.Finished
	if j.Running {
		end = time.Now()
	}

	return JobView{
		ID: j.ID, Connector: j.Connector, Action: j.Action, Label: j.Label,
		Running: j.Running, ExitCode: j.ExitCode, Error: j.Error,
		Output: j.redact.apply(string(j.out)), Seconds: int(end.Sub(j.Started).Seconds()),
	}
}

type jobs struct {
	mu      sync.Mutex
	byID    map[string]*Job
	running map[string]*Job // by connector
}

func (js *jobs) get(id string) *Job {
	js.mu.Lock()
	defer js.mu.Unlock()

	return js.byID[id]
}

// start runs args in the background, or returns the job that is already
// running for this connector.
func (js *jobs) start(p Paths, connector string, a Action, args []string, redact redactor, done func(*Job)) (*Job, bool) {
	js.mu.Lock()
	defer js.mu.Unlock()

	if j := js.running[connector]; j != nil {
		return j, false
	}

	// forget finished jobs older than an hour
	for id, j := range js.byID {
		j.mu.Lock()
		old := !j.Running && time.Since(j.Finished) > time.Hour
		j.mu.Unlock()

		if old {
			delete(js.byID, id)
		}
	}

	j := &Job{ID: randomToken()[:16], Connector: connector, Action: a.ID, Label: a.Label, Started: time.Now(), Running: true, redact: redact}
	js.byID[j.ID] = j
	js.running[connector] = j

	timeout := time.Duration(a.Timeout) * time.Second
	if timeout == 0 {
		timeout = 2 * time.Minute
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()

		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		cmd.Env = p.commandEnv()
		cmd.Dir = p.Home
		cmd.Stdout = j
		cmd.Stderr = j
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
		cmd.WaitDelay = 5 * time.Second

		err := cmd.Run()

		j.mu.Lock()
		j.Running = false
		j.Finished = time.Now()
		j.ExitCode = cmd.ProcessState.ExitCode()

		switch {
		case ctx.Err() == context.DeadlineExceeded:
			j.Error = "stopped after " + timeout.String()
		case err != nil && j.ExitCode < 0:
			j.Error = strings.TrimSpace(err.Error())
		}
		j.mu.Unlock()

		js.mu.Lock()
		delete(js.running, connector)
		js.mu.Unlock()

		if done != nil {
			done(j)
		}
	}()

	return j, true
}
