package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
	"time"
)

// Job is a long action (publish, update all) whose progress the UI polls.
type Job struct {
	ID       string            `json:"id"`
	Kind     string            `json:"kind"`
	Slug     string            `json:"slug,omitempty"`
	Status   string            `json:"status"` // running | ok | warning | failed
	Lines    []string          `json:"lines"`
	Started  time.Time         `json:"started"`
	Finished *time.Time        `json:"finished,omitempty"`
	Result   map[string]string `json:"result,omitempty"`
	mu       sync.Mutex
}

func (j *Job) Logf(f string, a ...any) {
	j.mu.Lock()
	defer j.mu.Unlock()
	line := time.Now().Format("15:04:05") + "  " + fmt.Sprintf(f, a...)
	j.Lines = append(j.Lines, line)
	if len(j.Lines) > 2000 {
		j.Lines = j.Lines[len(j.Lines)-2000:]
	}
}

func (j *Job) Set(k, v string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.Result == nil {
		j.Result = map[string]string{}
	}
	j.Result[k] = v
}

func (j *Job) finish(status string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	now := time.Now()
	j.Status, j.Finished = status, &now
}

// JobView is a copy of a job for JSON.
type JobView struct {
	ID       string            `json:"id"`
	Kind     string            `json:"kind"`
	Slug     string            `json:"slug,omitempty"`
	Status   string            `json:"status"`
	Lines    []string          `json:"lines"`
	Started  time.Time         `json:"started"`
	Finished *time.Time        `json:"finished,omitempty"`
	Result   map[string]string `json:"result,omitempty"`
}

// Snapshot copies the job for JSON.
func (j *Job) Snapshot() JobView {
	j.mu.Lock()
	defer j.mu.Unlock()
	cp := JobView{ID: j.ID, Kind: j.Kind, Slug: j.Slug, Status: j.Status, Started: j.Started, Finished: j.Finished,
		Lines: append([]string(nil), j.Lines...)}
	if j.Result != nil {
		cp.Result = map[string]string{}
		for k, v := range j.Result {
			cp.Result[k] = v
		}
	}
	return cp
}

func (j *Job) running() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.Status == "running"
}

func (j *Job) finishedBefore(d time.Duration) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.Finished != nil && time.Since(*j.Finished) > d
}

type Jobs struct {
	mu     sync.Mutex
	jobs   map[string]*Job
	bySlug map[string]*Job // the running job of each tenant
	global *Job            // a running job across tenants (update all)
}

func NewJobs() *Jobs { return &Jobs{jobs: map[string]*Job{}, bySlug: map[string]*Job{}} }

var ErrBusy = fmt.Errorf("something is already running for this client; wait for it to finish")

// Start runs fn as a job. slug "" = a job across all tenants (excludes every other job).
func (js *Jobs) Start(kind, slug string, fn func(j *Job) string) (*Job, error) {
	js.mu.Lock()
	defer js.mu.Unlock()
	js.gcLocked()
	if js.global != nil && js.global.running() {
		return nil, ErrBusy
	}
	if slug == "" {
		for _, r := range js.bySlug {
			if r.running() {
				return nil, ErrBusy
			}
		}
	} else if r := js.bySlug[slug]; r != nil && r.running() {
		return nil, ErrBusy
	}
	b := make([]byte, 8)
	rand.Read(b)
	j := &Job{ID: hex.EncodeToString(b), Kind: kind, Slug: slug, Status: "running", Started: time.Now(), Lines: []string{}}
	js.jobs[j.ID] = j
	if slug == "" {
		js.global = j
	} else {
		js.bySlug[slug] = j
	}
	go func() {
		status := "failed"
		defer func() {
			if r := recover(); r != nil {
				j.Logf("✗ crashed: %v", r)
				status = "failed"
			}
			j.finish(status)
		}()
		status = fn(j)
	}()
	return j, nil
}

// Busy reports whether a job is running for the tenant (or across all).
func (js *Jobs) Busy(slug string) bool {
	js.mu.Lock()
	defer js.mu.Unlock()
	if js.global != nil && js.global.running() {
		return true
	}
	r := js.bySlug[slug]
	return r != nil && r.running()
}

func (js *Jobs) Get(id string) *Job {
	js.mu.Lock()
	defer js.mu.Unlock()
	return js.jobs[id]
}

// Latest is the newest job of a tenant (nil when none since the console started).
func (js *Jobs) Latest(slug string) *Job {
	js.mu.Lock()
	defer js.mu.Unlock()
	return js.bySlug[slug]
}

// gcLocked forgets finished jobs older than an hour (they may hold a one-time password).
func (js *Jobs) gcLocked() {
	for id, j := range js.jobs {
		if j.finishedBefore(time.Hour) {
			delete(js.jobs, id)
			if js.bySlug[j.Slug] == j {
				delete(js.bySlug, j.Slug)
			}
		}
	}
}
