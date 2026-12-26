package model

import "time"

// TaskStatus 是抓取任务的生命周期状态。
type TaskStatus string

const (
	TaskPending   TaskStatus = "pending"   // 待执行
	TaskRunning   TaskStatus = "running"   // 执行中
	TaskDone      TaskStatus = "done"      // 成功
	TaskFailed    TaskStatus = "failed"    // 失败
	TaskCancelled TaskStatus = "cancelled" // 已取消
)

// Task 是一个抓取任务，对应一个具体 URL 的执行单元。
//
// 任务由 HTTP API 提交（或由 CrawlRequest 展开而来），
// 落在 store 的 tasks 表中，由 Scheduler 轮询执行。
type Task struct {
	Traversal
	ScheduleID int64      `json:"schedule_id,omitempty"` // 周期任务的来源计划，手动任务为 0
	ID         int64      `json:"id"`                    // 自增主键
	URL        string     `json:"url"`                   // 目标 URL
	Fields     []string   `json:"fields"`                // 语义字段名列表，如 ["price_list", "avg_price"]
	Status     TaskStatus `json:"status"`                // 当前状态
	Priority   int        `json:"priority"`              // 优先级，越大越先执行
	ResultID   int64      `json:"result_id"`             // 成功后关联的 scrape_results.id
	ErrorMsg   string     `json:"error_msg,omitempty"`   // 失败原因
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

// CrawlRequest 是 HTTP API 提交的语义化抓取请求。
//
// 它不是单个任务，而是「按站点 / 省份 / 品种」的抓取意图，
// 由 task.Expand 展开成多个具体 URL 的 Task。
type CrawlRequest struct {
	Traversal
	Site     string   `json:"site"`          // 站点标识：cnhnb | roujiaosuo | all（空=all）
	Province string   `json:"province"`      // 省份名，指定品种时可留空查询全国
	AllProv  bool     `json:"all_provinces"` // 是否遍历该站点支持的所有省份
	Category string   `json:"category"`      // 品种/分类名或关键词（支持范围由站点决定）
	Fields   []string `json:"fields"`        // 语义字段名，空则按站点默认字段
}
