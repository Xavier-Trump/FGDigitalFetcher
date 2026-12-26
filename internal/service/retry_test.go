package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

func TestAPIRetryFailedTaskRequeuesInPlace(t *testing.T) {
	api, st := newTestAPI(t)
	h := api.Routes()
	ctx := context.Background()

	id, err := st.EnqueueTask(ctx, &model.Task{
		URL:    "https://example.com/retry/in-place",
		Fields: []string{"title", "category"},
	})
	if err != nil {
		t.Fatalf("EnqueueTask: %v", err)
	}
	if err := st.UpdateTaskStatus(ctx, id, model.TaskFailed, 99, "network down"); err != nil {
		t.Fatalf("UpdateTaskStatus: %v", err)
	}

	rr := doReq(t, h, http.MethodPost, fmt.Sprintf("/api/tasks/%d/retry", id), "")
	if rr.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body=%s", rr.Code, rr.Body.String())
	}
	assertJSONContentType(t, rr)

	var resp struct {
		TaskID int64 `json:"task_id"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.TaskID != id {
		t.Errorf("response task_id = %d, want %d", resp.TaskID, id)
	}

	got, err := st.GetTask(ctx, id)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if got == nil {
		t.Fatalf("task %d disappeared after retry", id)
	}
	if got.Status != model.TaskPending {
		t.Errorf("status = %q, want %q", got.Status, model.TaskPending)
	}
	if got.ErrorMsg != "" {
		t.Errorf("error_msg = %q, want empty", got.ErrorMsg)
	}
	if got.ResultID != 0 {
		t.Errorf("result_id = %d, want 0", got.ResultID)
	}

	pending, err := st.ListTasks(ctx, model.TaskPending, 100)
	if err != nil {
		t.Fatalf("ListTasks(pending): %v", err)
	}
	if len(pending) != 1 || pending[0].ID != id {
		t.Errorf("pending tasks = %+v, want only original task %d", pending, id)
	}
	failed, err := st.ListTasks(ctx, model.TaskFailed, 100)
	if err != nil {
		t.Fatalf("ListTasks(failed): %v", err)
	}
	if len(failed) != 0 {
		t.Errorf("failed tasks = %+v, want none after retry", failed)
	}
}

func TestAPIRetryTaskRejectsNonFailedStatuses(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   model.TaskStatus
		resultID int64
		errMsg   string
	}{
		{name: "pending", status: model.TaskPending},
		{name: "running", status: model.TaskRunning},
		{name: "done", status: model.TaskDone, resultID: 42},
		{name: "cancelled", status: model.TaskCancelled, errMsg: "cancelled by user"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api, st := newTestAPI(t)
			h := api.Routes()
			ctx := context.Background()

			id, err := st.EnqueueTask(ctx, &model.Task{URL: "https://example.com/retry/conflict"})
			if err != nil {
				t.Fatalf("EnqueueTask: %v", err)
			}
			if err := st.UpdateTaskStatus(ctx, id, tc.status, tc.resultID, tc.errMsg); err != nil {
				t.Fatalf("UpdateTaskStatus: %v", err)
			}

			rr := doReq(t, h, http.MethodPost, fmt.Sprintf("/api/tasks/%d/retry", id), "")
			if rr.Code != http.StatusConflict {
				t.Fatalf("status = %d, want 409; body=%s", rr.Code, rr.Body.String())
			}
			assertJSONContentType(t, rr)
			if msg := decodeError(t, rr); msg == "" {
				t.Error("error message is empty")
			}

			got, err := st.GetTask(ctx, id)
			if err != nil {
				t.Fatalf("GetTask: %v", err)
			}
			if got.Status != tc.status || got.ResultID != tc.resultID || got.ErrorMsg != tc.errMsg {
				t.Errorf("task changed after rejected retry: got %+v", got)
			}
		})
	}
}

func TestAPIRetryTaskNotFound(t *testing.T) {
	api, _ := newTestAPI(t)
	rr := doReq(t, api.Routes(), http.MethodPost, "/api/tasks/999999/retry", "")

	if rr.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body=%s", rr.Code, rr.Body.String())
	}
	assertJSONContentType(t, rr)
	if msg := decodeError(t, rr); msg == "" {
		t.Error("error message is empty")
	}
}

func TestAPIRetryTaskInvalidID(t *testing.T) {
	api, _ := newTestAPI(t)
	h := api.Routes()

	for _, id := range []string{"0", "-1", "abc", "12x", "999999999999999999999999"} {
		t.Run(id, func(t *testing.T) {
			rr := doReq(t, h, http.MethodPost, "/api/tasks/"+id+"/retry", "")
			if rr.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body=%s", rr.Code, rr.Body.String())
			}
			assertJSONContentType(t, rr)
			if msg := decodeError(t, rr); msg == "" {
				t.Error("error message is empty")
			}
		})
	}
}

func TestAPIRetryTaskRepeatedRequestSucceedsOnce(t *testing.T) {
	api, st := newTestAPI(t)
	h := api.Routes()
	ctx := context.Background()

	id, err := st.EnqueueTask(ctx, &model.Task{URL: "https://example.com/retry/repeated"})
	if err != nil {
		t.Fatalf("EnqueueTask: %v", err)
	}
	if err := st.UpdateTaskStatus(ctx, id, model.TaskFailed, 0, "first execution failed"); err != nil {
		t.Fatalf("UpdateTaskStatus: %v", err)
	}

	const attempts = 8
	start := make(chan struct{})
	codes := make(chan int, attempts)
	var wg sync.WaitGroup
	for range attempts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			rr := doReq(t, h, http.MethodPost, fmt.Sprintf("/api/tasks/%d/retry", id), "")
			codes <- rr.Code
		}()
	}
	close(start)
	wg.Wait()
	close(codes)

	accepted, conflicts := 0, 0
	for code := range codes {
		switch code {
		case http.StatusAccepted:
			accepted++
		case http.StatusConflict:
			conflicts++
		default:
			t.Errorf("concurrent retry status = %d, want 202 or 409", code)
		}
	}
	if accepted != 1 || conflicts != attempts-1 {
		t.Errorf("accepted = %d, conflicts = %d, want 1 and %d", accepted, conflicts, attempts-1)
	}

	pending, err := st.ListTasks(ctx, model.TaskPending, 100)
	if err != nil {
		t.Fatalf("ListTasks(pending): %v", err)
	}
	if len(pending) != 1 || pending[0].ID != id {
		t.Errorf("pending tasks = %+v, want only task %d once", pending, id)
	}
}

type statusTotals struct {
	Fetched uint64 `json:"fetched"`
	Cached  uint64 `json:"cached"`
	Failed  uint64 `json:"failed"`
}

type statusPayload struct {
	Totals statusTotals `json:"totals"`
}

func readAPIStatus(t *testing.T, h http.Handler) statusPayload {
	t.Helper()
	rr := doReq(t, h, http.MethodGet, "/api/status", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/status status = %d, want 200; body=%s", rr.Code, rr.Body.String())
	}
	assertJSONContentType(t, rr)
	var body statusPayload
	if err := json.NewDecoder(rr.Body).Decode(&body); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	return body
}

func waitAPITotals(t *testing.T, h http.Handler, want statusTotals, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last statusTotals
	for time.Now().Before(deadline) {
		last = readAPIStatus(t, h).Totals
		if last == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("status totals = %+v, want %+v", last, want)
}

func TestAPIStatusTotalsAreProcessCumulative(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	exec := newFakeExecutor()

	const (
		fetchedURL       = "https://example.com/status/fetched"
		cachedURL        = "https://example.com/status/cached"
		failedURL        = "https://example.com/status/failed"
		secondFetchedURL = "https://example.com/status/fetched-again"
	)
	if err := st.SaveResult(ctx, cleanResult(cachedURL)); err != nil {
		t.Fatalf("SaveResult: %v", err)
	}
	cachedID, err := st.GetResultIDByURL(ctx, cachedURL)
	if err != nil || cachedID == 0 {
		t.Fatalf("GetResultIDByURL(cached) = %d, err=%v", cachedID, err)
	}

	exec.fn = func(_ context.Context, url string, _ []string) (*model.ScrapeResult, error) {
		if url == failedURL {
			return nil, errors.New("expected execution failure")
		}
		return cleanResult(url), nil
	}
	sched := newTestScheduler(t, st, exec, 3)
	api := NewAPI(st, sched)
	h := api.Routes()

	if got := readAPIStatus(t, h).Totals; got != (statusTotals{}) {
		t.Fatalf("initial totals = %+v, want all zeros", got)
	}

	fields := []string{"category", "avg_price"}
	ids := make([]int64, 0, 3)
	for _, rawURL := range []string{fetchedURL, cachedURL, failedURL} {
		id, err := st.EnqueueTask(ctx, &model.Task{URL: rawURL, Fields: fields})
		if err != nil {
			t.Fatalf("EnqueueTask(%s): %v", rawURL, err)
		}
		ids = append(ids, id)
	}

	runCtx, cancel := context.WithCancel(context.Background())
	runDone := make(chan struct{})
	go func() {
		_ = sched.Run(runCtx)
		close(runDone)
	}()
	defer func() {
		cancel()
		select {
		case <-runDone:
		case <-time.After(2 * time.Second):
			t.Error("scheduler did not stop after cancellation")
		}
	}()

	fetched := waitTaskStatus(t, st, ids[0], model.TaskDone, 10*time.Second)
	cached := waitTaskStatus(t, st, ids[1], model.TaskDone, 10*time.Second)
	waitTaskStatus(t, st, ids[2], model.TaskFailed, 10*time.Second)
	waitAPITotals(t, h, statusTotals{Fetched: 1, Cached: 1, Failed: 1}, 10*time.Second)

	if fetched.ResultID == 0 {
		t.Errorf("fetched task result_id = 0, want non-zero")
	}
	if cached.ResultID != cachedID {
		t.Errorf("cached task result_id = %d, want %d", cached.ResultID, cachedID)
	}
	if got := exec.callCount(fetchedURL); got != 1 {
		t.Errorf("executor calls for fetched URL = %d, want 1", got)
	}
	if got := exec.callCount(cachedURL); got != 0 {
		t.Errorf("executor calls for cached URL = %d, want 0", got)
	}
	if got := exec.callCount(failedURL); got != 1 {
		t.Errorf("executor calls for failed URL = %d, want 1", got)
	}

	secondID, err := st.EnqueueTask(ctx, &model.Task{URL: secondFetchedURL, Fields: fields})
	if err != nil {
		t.Fatalf("EnqueueTask(second fetched): %v", err)
	}
	waitTaskStatus(t, st, secondID, model.TaskDone, 10*time.Second)
	waitAPITotals(t, h, statusTotals{Fetched: 2, Cached: 1, Failed: 1}, 10*time.Second)
}
