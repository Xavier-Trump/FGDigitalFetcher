// Package store 提供数据持久化能力。
//
// 当前使用 SQLite，通过 Store 接口隔离实现，
// 将来换 PostgreSQL 只需新增实现，调用方不变。
package store

import (
	"context"
	"time"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/model"
)

// Store 是数据持久化的抽象接口。
type Store interface {
	// --- 抓取结果 ---

	// SaveResult 保存一条抓取结果，URL 已存在则更新（upsert）
	SaveResult(ctx context.Context, r *model.ScrapeResult) error

	// GetResult 根据 ID 查询单条结果
	GetResult(ctx context.Context, id int64) (*model.ScrapeResult, error)

	// GetResultByURL 根据 URL 查询最新的抓取结果
	GetResultByURL(ctx context.Context, url string) (*model.ScrapeResult, error)

	// ListResults 分页查询结果列表
	ListResults(ctx context.Context, offset, limit int) ([]*model.ScrapeResult, error)
	ListHistory(ctx context.Context, url string, from, until time.Time, offset, limit int) ([]*model.ScrapeResult, error)

	// DeleteResult 软删除一条结果（标记 is_deleted，不物理删除）
	DeleteResult(ctx context.Context, id int64) error

	// --- 去重 ---

	// IsDuplicate 判断 URL 在 ttl 内是否已抓取过
	IsDuplicate(ctx context.Context, url string, ttl time.Duration) (bool, error)

	// --- 任务 ---

	// EnqueueTask 入队一个新任务，返回生成的任务 ID。
	EnqueueTask(ctx context.Context, t *model.Task) (int64, error)

	// ListTasks 按状态查询任务，按 priority DESC、id ASC 排序。
	ListTasks(ctx context.Context, status model.TaskStatus, limit int) ([]*model.Task, error)

	// GetTask 查询单个任务，不存在时返回 (nil, nil)。
	GetTask(ctx context.Context, id int64) (*model.Task, error)

	// UpdateTaskStatus 更新任务状态，并可选写回关联结果 ID 与错误信息。
	UpdateTaskStatus(ctx context.Context, id int64, status model.TaskStatus, resultID int64, errMsg string) error

	LoadCheckpoint(context.Context, int64) ([]byte, error)
	SaveCheckpoint(context.Context, int64, []byte) error

	// RecoverRunning 在调度器启动时一次性恢复上次中断的任务。
	RecoverRunning(ctx context.Context) error

	// ClaimTask 仅可认领仍在等待的任务。
	ClaimTask(ctx context.Context, id int64) (bool, error)

	// RetryTask 仅将失败任务原地重新入队。
	RetryTask(ctx context.Context, id int64) (bool, error)

	// GetResultIDByURL 根据 URL 查询已保存结果的 ID，用于任务关联结果；无则返回 0。
	GetResultIDByURL(ctx context.Context, url string) (int64, error)

	// CommitResult 在同一事务内保存当前结果、追加历史并完成任务。
	CommitResult(ctx context.Context, taskID int64, result *model.ScrapeResult) (int64, error)

	CreateSchedule(ctx context.Context, schedule *model.Schedule) (int64, error)
	ListSchedules(ctx context.Context) ([]*model.Schedule, error)
	SetSchedulePaused(ctx context.Context, id int64, paused bool, now time.Time) (*model.Schedule, error)
	DeleteSchedule(ctx context.Context, id int64) (bool, error)
	DispatchDue(ctx context.Context, now time.Time) error
}
