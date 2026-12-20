package rpc

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/shashwatpandeyoffcog/kairos/internal/gen/kairos/v1"
	"github.com/shashwatpandeyoffcog/kairos/internal/store/q"
)

func stateToProto(s q.JobState) v1.JobState {
	if v, ok := v1.JobState_value["JOB_STATE_"+strings.ToUpper(string(s))]; ok {
		return v1.JobState(v)
	}
	return v1.JobState_JOB_STATE_UNSPECIFIED
}

func stateFromProto(s v1.JobState) (q.JobState, bool) {
	if s == v1.JobState_JOB_STATE_UNSPECIFIED {
		return "", false
	}
	return q.JobState(strings.ToLower(strings.TrimPrefix(s.String(), "JOB_STATE_"))), true
}

func jsonToStruct(b []byte) *structpb.Struct {
	if len(b) == 0 {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		// non-object JSON (e.g. a bare string result): wrap it
		var v any
		if json.Unmarshal(b, &v) != nil {
			return nil
		}
		m = map[string]any{"value": v}
	}
	s, err := structpb.NewStruct(m)
	if err != nil {
		return nil
	}
	return s
}

func structToJSON(s *structpb.Struct) ([]byte, error) {
	if s == nil {
		return []byte("{}"), nil
	}
	return s.MarshalJSON()
}

func tsPtr(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func optStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func jobToProto(j q.Job, queueName string) *v1.Job {
	out := &v1.Job{
		Id: j.ID.String(), Queue: queueName, Kind: j.Kind, Priority: int32(j.Priority), State: stateToProto(j.State),
		RunAt: timestamppb.New(j.RunAt), Attempts: j.Attempts, MaxAttempts: j.MaxAttempts, TimeoutSeconds: j.TimeoutS,
		Deadline: tsPtr(j.DeadlineAt), IdempotencyKey: str(j.IdempotencyKey), ConcurrencyKey: str(j.ConcurrencyKey),
		LastError: str(j.LastError), WorkflowNode: str(j.WorkflowNode), PartitionId: int32(j.PartitionID),
		LeaseExpiresAt: tsPtr(j.LeaseExpiresAt), LeaseWorkerId: str(j.LeaseWorkerID),
		CreatedAt: timestamppb.New(j.CreatedAt), FinishedAt: tsPtr(j.FinishedAt),
		PayloadSensitive: j.PayloadSensitive, NodeKind: string(j.NodeKind),
		Result: jsonToStruct(j.Result),
	}
	if !j.PayloadSensitive {
		out.Payload = jsonToStruct(j.Payload)
	}
	if j.WorkflowRunID != nil {
		out.WorkflowRunId = j.WorkflowRunID.String()
	}
	return out
}

// Cursor encodes keyset positions as opaque page tokens.
type pageCursor struct {
	T  time.Time `json:"t"`
	ID uuid.UUID `json:"i"`
}

func encodeCursor(t time.Time, id uuid.UUID) string {
	b, _ := json.Marshal(pageCursor{t, id})
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(tok string) (*time.Time, *uuid.UUID, bool) {
	if tok == "" {
		return nil, nil, true
	}
	raw, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil {
		return nil, nil, false
	}
	var c pageCursor
	if json.Unmarshal(raw, &c) != nil {
		return nil, nil, false
	}
	return &c.T, &c.ID, true
}

func pageSize(n int32) int32 {
	if n <= 0 || n > 200 {
		return 50
	}
	return n
}
