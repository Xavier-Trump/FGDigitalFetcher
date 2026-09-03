package store

import (
	"context"
	"testing"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

// TestTaskLifecycle 验证任务从入队到完成的全流程状态流转。
func TestTaskLifecycle(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	id, err := s.EnqueueTask(ctx, &model.Task{URL: "https://example.com/item/1", Fields: []string{"price"}})
	if err != nil {
		t.Fatalf("EnqueueTask: %v", err)
	}
	if id == 0 {
		t.Fatal("expected non-zero task id")
	}

	pending, err := s.ListTasks(ctx, model.TaskPending, 10)
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	if len(pending) != 1 {
		t.Fatalf("expected 1 pending task, got %d", len(pending))
	}
	if pending[0].URL != "https://example.com/item/1" {
		t.Errorf("url = %q", pending[0].URL)
	}
	if len(pending[0].Fields) != 1 || pending[0].Fields[0] != "price" {
		t.Errorf("fields = %v", pending[0].Fields)
	}

	if err := s.UpdateTaskStatus(ctx, id, model.TaskRunning, 0, ""); err != nil {
		t.Fatalf("UpdateTaskStatus running: %v", err)
	}
	if err := s.UpdateTaskStatus(ctx, id, model.TaskDone, 42, ""); err != nil {
		t.Fatalf("UpdateTaskStatus done: %v", err)
	}

	got, err := s.GetTask(ctx, id)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if got == nil {
		t.Fatal("expected task, got nil")
	}
	if got.Status != model.TaskDone {
		t.Errorf("status = %q, want done", got.Status)
	}
	if got.ResultID != 42 {
		t.Errorf("result id = %d, want 42", got.ResultID)
	}

	pending, _ = s.ListTasks(ctx, model.TaskPending, 10)
	if len(pending) != 0 {
		t.Errorf("expected 0 pending after done, got %d", len(pending))
	}
}

// TestGetResultIDByURL 验证按 URL 反查结果 ID。
func TestGetResultIDByURL(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	id, err := s.GetResultIDByURL(ctx, "https://example.com/x")
	if err != nil {
		t.Fatalf("GetResultIDByURL: %v", err)
	}
	if id != 0 {
		t.Errorf("expected 0 before save, got %d", id)
	}

	r := sampleResult()
	if err := s.SaveResult(ctx, r); err != nil {
		t.Fatalf("SaveResult: %v", err)
	}
	id, err = s.GetResultIDByURL(ctx, r.URL)
	if err != nil {
		t.Fatalf("GetResultIDByURL after save: %v", err)
	}
	if id == 0 {
		t.Error("expected non-zero result id after save")
	}
}
