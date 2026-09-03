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

	// DeleteResult 软删除一条结果（标记 is_deleted，不物理删除）
	DeleteResult(ctx context.Context, id int64) error

	// --- 去重 ---

	// IsDuplicate 判断 URL 在 ttl 内是否已抓取过
	IsDuplicate(ctx context.Context, url string, ttl time.Duration) (bool, error)
}
