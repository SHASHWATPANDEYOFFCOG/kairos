package copilot

// Tool result shapes. Runners return these (serialised as JSON), so the
// hosted model and the local responder read the same compact data.

type JobInfo struct {
	ID            string      `json:"id"`
	Kind          string      `json:"kind"`
	Queue         string      `json:"queue"`
	State         string      `json:"state"`
	Attempts      int32       `json:"attempts"`
	MaxAttempts   int32       `json:"max_attempts"`
	LastError     string      `json:"last_error,omitempty"`
	WorkflowRunID string      `json:"workflow_run_id,omitempty"`
	Fingerprint   string      `json:"fingerprint,omitempty"`
	Triage        *TriageInfo `json:"triage,omitempty"`
}

type TriageInfo struct {
	Summary        string `json:"summary"`
	SuspectedCause string `json:"suspected_cause"`
	Confidence     string `json:"confidence"`
}

type DeadGroup struct {
	Fingerprint string `json:"fingerprint"`
	Signature   string `json:"signature"`
	SampleError string `json:"sample_error"`
	Kind        string `json:"kind"`
	Queue       string `json:"queue"`
	Count       int    `json:"count"`
	SampleJobID string `json:"sample_job_id"`
}

type DeadJobs struct {
	Total  int         `json:"total"`
	Groups []DeadGroup `json:"groups"`
}

type QueueInfo struct {
	Name             string           `json:"name"`
	Paused           bool             `json:"paused"`
	Depth            map[string]int64 `json:"depth_by_state,omitempty"`
	Inflight         int32            `json:"inflight"`
	OldestReadyLagS  float64          `json:"oldest_ready_lag_seconds"`
	DispatchedPerSec float64          `json:"dispatched_per_sec"`
	MaxConcurrency   int32            `json:"max_concurrency"`
}

type NodeInfo struct {
	ID         string `json:"id"`
	Live       bool   `json:"live"`
	Partitions int32  `json:"partitions_owned"`
}

type ClusterInfo struct {
	Nodes           []NodeInfo `json:"nodes"`
	TotalPartitions int        `json:"total_partitions"`
	Unowned         int        `json:"unowned_partitions"`
}

type KnowledgeHit struct {
	DocID   string `json:"doc_id"`
	Title   string `json:"title"`
	Section string `json:"section"`
	Source  string `json:"source"`
	Snippet string `json:"snippet"`
}

type RunNodeInfo struct {
	Node  string `json:"node"`
	State string `json:"state"`
	JobID string `json:"job_id,omitempty"`
}

type RunInfo struct {
	ID       string        `json:"id"`
	Workflow string        `json:"workflow"`
	State    string        `json:"state"`
	Nodes    []RunNodeInfo `json:"nodes"`
}
