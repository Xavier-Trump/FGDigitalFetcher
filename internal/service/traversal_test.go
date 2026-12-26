package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

type traversalTaskList struct {
	Count int          `json:"count"`
	Tasks []model.Task `json:"tasks"`
}

type traversalScheduleList struct {
	Count     int               `json:"count"`
	Schedules []*model.Schedule `json:"schedules"`
}

func requireTraversalStatus(t *testing.T, rr *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rr.Code != want {
		t.Fatalf("status = %d, want %d; body=%s", rr.Code, want, rr.Body.String())
	}
}

func decodeTraversalResponse[T any](t *testing.T, rr *httptest.ResponseRecorder) T {
	t.Helper()
	var body T
	if err := json.NewDecoder(rr.Body).Decode(&body); err != nil {
		t.Fatalf("decode response: %v; body=%s", err, rr.Body.String())
	}
	return body
}

func listTasksThroughAPI(t *testing.T, h http.Handler) traversalTaskList {
	t.Helper()
	rr := doReq(t, h, http.MethodGet, "/api/tasks?limit=1000", "")
	requireTraversalStatus(t, rr, http.StatusOK)
	return decodeTraversalResponse[traversalTaskList](t, rr)
}

func listSchedulesThroughAPI(t *testing.T, h http.Handler) traversalScheduleList {
	t.Helper()
	rr := doReq(t, h, http.MethodGet, "/api/schedules", "")
	requireTraversalStatus(t, rr, http.StatusOK)
	return decodeTraversalResponse[traversalScheduleList](t, rr)
}

func TestAPITasksTraversalRoundTrip(t *testing.T) {
	api, _ := newTestAPI(t)
	h := api.Routes()
	want := model.Traversal{MaxPages: 4, MaxDetails: 12}

	rr := doReq(t, h, http.MethodPost, "/api/tasks", `{
		"url":"https://www.roujiaosuo.com/mall/search.php?catid=0&cangku=3",
		"max_pages":4,
		"max_details":12
	}`)
	requireTraversalStatus(t, rr, http.StatusAccepted)
	submitted := decodeTraversalResponse[struct {
		TaskID int64 `json:"task_id"`
	}](t, rr)

	detailRR := doReq(t, h, http.MethodGet, "/api/tasks/"+traversalTaskPath(submitted.TaskID), "")
	requireTraversalStatus(t, detailRR, http.StatusOK)
	got := decodeTraversalResponse[model.Task](t, detailRR)
	if got.Traversal != want {
		t.Errorf("task traversal = %+v, want %+v", got.Traversal, want)
	}

	listed := listTasksThroughAPI(t, h)
	if listed.Count != 1 || len(listed.Tasks) != 1 {
		t.Fatalf("task count = %d, len(tasks) = %d, want 1", listed.Count, len(listed.Tasks))
	}
	if listed.Tasks[0].ID != submitted.TaskID || listed.Tasks[0].Traversal != want {
		t.Errorf("listed task = %+v, want id=%d traversal=%+v", listed.Tasks[0], submitted.TaskID, want)
	}
}

func traversalTaskPath(id int64) string {
	return strconv.FormatInt(id, 10)
}

func TestAPITasksTraversalRejectsInvalidWithoutEnqueue(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		wantText string
	}{
		{
			name:     "upper bound",
			body:     `{"url":"https://www.roujiaosuo.com/mall/search.php","max_pages":101}`,
			wantText: "between 0 and 100",
		},
		{
			name:     "negative details",
			body:     `{"url":"https://www.roujiaosuo.com/mall/search.php","max_details":-1}`,
			wantText: "between 0 and 100",
		},
		{
			name:     "unsupported site",
			body:     `{"url":"https://example.com/page","max_pages":2}`,
			wantText: "roujiaosuo mall search URL",
		},
		{
			name:     "missing item list",
			body:     `{"url":"https://www.roujiaosuo.com/mall/search.php","fields":["total"],"max_pages":2}`,
			wantText: "requires item_list",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api, st := newTestAPI(t)
			h := api.Routes()

			rr := doReq(t, h, http.MethodPost, "/api/tasks", tc.body)
			requireTraversalStatus(t, rr, http.StatusBadRequest)
			if msg := decodeError(t, rr); !strings.Contains(msg, tc.wantText) {
				t.Errorf("error = %q, want to contain %q", msg, tc.wantText)
			}

			if listed := listTasksThroughAPI(t, h); listed.Count != 0 || len(listed.Tasks) != 0 {
				t.Errorf("invalid request enqueued tasks: %+v", listed.Tasks)
			}
			pending, err := st.ListTasks(context.Background(), model.TaskPending, 1000)
			if err != nil {
				t.Fatalf("ListTasks: %v", err)
			}
			if len(pending) != 0 {
				t.Errorf("store contains %d tasks after rejected request, want 0", len(pending))
			}
		})
	}
}

func TestAPITasksSinglePageDefaultCompatible(t *testing.T) {
	api, _ := newTestAPI(t)
	h := api.Routes()

	rr := doReq(t, h, http.MethodPost, "/api/tasks", `{"url":"https://example.com/page","fields":["title"]}`)
	requireTraversalStatus(t, rr, http.StatusAccepted)
	submitted := decodeTraversalResponse[struct {
		TaskID int64 `json:"task_id"`
	}](t, rr)

	detailRR := doReq(t, h, http.MethodGet, "/api/tasks/"+traversalTaskPath(submitted.TaskID), "")
	requireTraversalStatus(t, detailRR, http.StatusOK)
	got := decodeTraversalResponse[model.Task](t, detailRR)
	if got.Traversal != (model.Traversal{}) {
		t.Errorf("default task traversal = %+v, want zero-value single-page mode", got.Traversal)
	}
}

func TestAPICrawlTraversalRoundTrip(t *testing.T) {
	api, _ := newTestAPI(t)
	h := api.Routes()
	want := model.Traversal{MaxPages: 3, MaxDetails: 7}

	rr := doReq(t, h, http.MethodPost, "/api/crawl", `{
		"site":"roujiaosuo",
		"all_provinces":true,
		"max_pages":3,
		"max_details":7
	}`)
	requireTraversalStatus(t, rr, http.StatusAccepted)
	submitted := decodeTraversalResponse[struct {
		Count   int     `json:"count"`
		TaskIDs []int64 `json:"task_ids"`
	}](t, rr)
	if submitted.Count < 2 || submitted.Count != len(submitted.TaskIDs) {
		t.Fatalf("crawl count = %d, len(task_ids) = %d, want equal and >= 2", submitted.Count, len(submitted.TaskIDs))
	}

	listed := listTasksThroughAPI(t, h)
	if listed.Count != submitted.Count || len(listed.Tasks) != submitted.Count {
		t.Fatalf("task count = %d, len(tasks) = %d, want %d", listed.Count, len(listed.Tasks), submitted.Count)
	}
	wantIDs := make(map[int64]bool, len(submitted.TaskIDs))
	for _, id := range submitted.TaskIDs {
		wantIDs[id] = true
	}
	for _, task := range listed.Tasks {
		if !wantIDs[task.ID] {
			t.Errorf("unexpected task id %d in list", task.ID)
		}
		if task.Traversal != want {
			t.Errorf("task %d traversal = %+v, want %+v", task.ID, task.Traversal, want)
		}
	}
}

func TestAPICrawlTraversalRejectsWithoutPartialEnqueue(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		wantText string
	}{
		{
			name:     "upper bound",
			body:     `{"site":"roujiaosuo","all_provinces":true,"max_pages":101}`,
			wantText: "between 0 and 100",
		},
		{
			name:     "mixed sites",
			body:     `{"all_provinces":true,"max_pages":2}`,
			wantText: "roujiaosuo mall search URL",
		},
		{
			name:     "missing item list",
			body:     `{"site":"roujiaosuo","all_provinces":true,"fields":["total"],"max_pages":2}`,
			wantText: "requires item_list",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api, st := newTestAPI(t)
			h := api.Routes()

			rr := doReq(t, h, http.MethodPost, "/api/crawl", tc.body)
			requireTraversalStatus(t, rr, http.StatusBadRequest)
			if msg := decodeError(t, rr); !strings.Contains(msg, tc.wantText) {
				t.Errorf("error = %q, want to contain %q", msg, tc.wantText)
			}

			if listed := listTasksThroughAPI(t, h); listed.Count != 0 || len(listed.Tasks) != 0 {
				t.Errorf("rejected crawl partially enqueued tasks: %+v", listed.Tasks)
			}
			pending, err := st.ListTasks(context.Background(), model.TaskPending, 1000)
			if err != nil {
				t.Fatalf("ListTasks: %v", err)
			}
			if len(pending) != 0 {
				t.Errorf("store contains %d tasks after rejected crawl, want 0", len(pending))
			}
		})
	}
}

func TestAPICrawlSinglePageDefaultCompatible(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "cnhnb legacy request", body: `{"site":"cnhnb","province":"广西"}`},
		{name: "roujiaosuo without traversal", body: `{"site":"roujiaosuo","province":"天津"}`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api, _ := newTestAPI(t)
			h := api.Routes()

			rr := doReq(t, h, http.MethodPost, "/api/crawl", tc.body)
			requireTraversalStatus(t, rr, http.StatusAccepted)
			submitted := decodeTraversalResponse[struct {
				Count   int     `json:"count"`
				TaskIDs []int64 `json:"task_ids"`
			}](t, rr)

			listed := listTasksThroughAPI(t, h)
			if listed.Count != submitted.Count || len(listed.Tasks) != submitted.Count {
				t.Fatalf("task count = %d, len(tasks) = %d, want %d", listed.Count, len(listed.Tasks), submitted.Count)
			}
			for _, task := range listed.Tasks {
				if task.Traversal != (model.Traversal{}) {
					t.Errorf("default task %d traversal = %+v, want zero-value single-page mode", task.ID, task.Traversal)
				}
			}
		})
	}
}

func TestAPISchedulesTraversalRoundTrip(t *testing.T) {
	api, _ := newTestAPI(t)
	h := api.Routes()
	want := model.Traversal{MaxPages: 4, MaxDetails: 9}

	rr := doReq(t, h, http.MethodPost, "/api/schedules", `{
		"site":"roujiaosuo",
		"province":"天津",
		"max_pages":4,
		"max_details":9,
		"every":"1h"
	}`)
	requireTraversalStatus(t, rr, http.StatusCreated)
	created := decodeTraversalResponse[model.Schedule](t, rr)
	if created.ID <= 0 {
		t.Fatalf("created schedule id = %d, want positive", created.ID)
	}
	if created.Traversal != want {
		t.Errorf("created traversal = %+v, want %+v", created.Traversal, want)
	}

	listed := listSchedulesThroughAPI(t, h)
	if listed.Count != 1 || len(listed.Schedules) != 1 {
		t.Fatalf("schedule count = %d, len(schedules) = %d, want 1", listed.Count, len(listed.Schedules))
	}
	if listed.Schedules[0].ID != created.ID || listed.Schedules[0].Traversal != want {
		t.Errorf("listed schedule = %+v, want id=%d traversal=%+v", listed.Schedules[0], created.ID, want)
	}
}

func TestAPISchedulesTraversalRejectsWithoutCreate(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		wantText string
	}{
		{
			name:     "upper bound",
			body:     `{"site":"roujiaosuo","province":"天津","max_pages":101,"every":"1h"}`,
			wantText: "between 0 and 100",
		},
		{
			name:     "unsupported site",
			body:     `{"site":"cnhnb","province":"广西","max_pages":2,"every":"1h"}`,
			wantText: "roujiaosuo mall search URL",
		},
		{
			name:     "mixed expanded sites",
			body:     `{"all_provinces":true,"max_pages":2,"every":"1h"}`,
			wantText: "roujiaosuo mall search URL",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api, st := newTestAPI(t)
			h := api.Routes()

			rr := doReq(t, h, http.MethodPost, "/api/schedules", tc.body)
			requireTraversalStatus(t, rr, http.StatusBadRequest)
			if msg := decodeError(t, rr); !strings.Contains(msg, tc.wantText) {
				t.Errorf("error = %q, want to contain %q", msg, tc.wantText)
			}

			if listed := listSchedulesThroughAPI(t, h); listed.Count != 0 || len(listed.Schedules) != 0 {
				t.Errorf("rejected schedule was persisted: %+v", listed.Schedules)
			}
			schedules, err := st.ListSchedules(context.Background())
			if err != nil {
				t.Fatalf("ListSchedules: %v", err)
			}
			if len(schedules) != 0 {
				t.Errorf("store contains %d schedules after rejected request, want 0", len(schedules))
			}
		})
	}
}

func TestAPISchedulesSinglePageDefaultCompatible(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{
			name: "cnhnb legacy schedule",
			body: `{"site":"cnhnb","province":"广西","every":"1h"}`,
		},
		{
			name: "roujiaosuo schedule without traversal",
			body: `{"site":"roujiaosuo","province":"天津","every":"1h"}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api, _ := newTestAPI(t)
			h := api.Routes()

			rr := doReq(t, h, http.MethodPost, "/api/schedules", tc.body)
			requireTraversalStatus(t, rr, http.StatusCreated)
			created := decodeTraversalResponse[model.Schedule](t, rr)
			if created.Traversal != (model.Traversal{}) {
				t.Errorf("created traversal = %+v, want zero-value single-page mode", created.Traversal)
			}

			listed := listSchedulesThroughAPI(t, h)
			if listed.Count != 1 || len(listed.Schedules) != 1 {
				t.Fatalf("schedule count = %d, len(schedules) = %d, want 1", listed.Count, len(listed.Schedules))
			}
			if listed.Schedules[0].Traversal != (model.Traversal{}) {
				t.Errorf("listed traversal = %+v, want zero-value single-page mode", listed.Schedules[0].Traversal)
			}
		})
	}
}
