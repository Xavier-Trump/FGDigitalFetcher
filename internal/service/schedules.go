package service

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
	"github.com/Xavier-Trump/FGDigitalFetcher/internal/task"
)

// handleListSchedules 返回全部定时抓取计划。
func (a *API) handleListSchedules(w http.ResponseWriter, r *http.Request) {
	schedules, err := a.store.ListSchedules(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if schedules == nil {
		schedules = []*model.Schedule{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"count":     len(schedules),
		"schedules": schedules,
	})
}

// handleCreateSchedule 校验语义化抓取请求与执行周期后创建定时计划。
func (a *API) handleCreateSchedule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		model.CrawlRequest
		Every   string `json:"every"`
		DailyAt string `json:"daily_at"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}

	urls := task.Expand(req.CrawlRequest)
	if len(urls) == 0 {
		writeError(w, http.StatusBadRequest, "no urls matched the request")
		return
	}
	for _, u := range urls {
		fields := req.Fields
		if len(fields) == 0 {
			fields = task.DefaultFields(u)
		}
		if err := req.Traversal.Validate(u, fields); err != nil {
			writeError(w, http.StatusBadRequest, "invalid traversal: "+err.Error())
			return
		}
	}

	schedule := &model.Schedule{
		CrawlRequest: req.CrawlRequest,
		Every:        req.Every,
		DailyAt:      req.DailyAt,
	}
	nextRun, err := schedule.NextAfter(time.Now())
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid schedule: "+err.Error())
		return
	}
	schedule.NextRun = nextRun
	id, err := a.store.CreateSchedule(r.Context(), schedule)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "create schedule: "+err.Error())
		return
	}
	schedule.ID = id
	writeJSON(w, http.StatusCreated, schedule)
}

// handleUpdateSchedule 暂停或恢复一个定时计划。
func (a *API) handleUpdateSchedule(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid schedule id")
		return
	}

	var req struct {
		Paused *bool `json:"paused"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	if req.Paused == nil {
		writeError(w, http.StatusBadRequest, "paused is required")
		return
	}

	schedule, err := a.store.SetSchedulePaused(r.Context(), id, *req.Paused, time.Now())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if schedule == nil {
		writeError(w, http.StatusNotFound, "schedule not found")
		return
	}
	writeJSON(w, http.StatusOK, schedule)
}

// handleDeleteSchedule 删除一个定时计划。
func (a *API) handleDeleteSchedule(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid schedule id")
		return
	}

	deleted, err := a.store.DeleteSchedule(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !deleted {
		writeError(w, http.StatusNotFound, "schedule not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
