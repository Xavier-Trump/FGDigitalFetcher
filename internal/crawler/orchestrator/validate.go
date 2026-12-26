package orchestrator

import (
	"fmt"
	"net/url"
)

// validateURL 对传入的 URL 做基本合法性检查。
//
// 这不是安全模块（内部系统不设黑白名单），只兜底拦截明显非法的输入：
//   - 非 http/https 协议（如 file://, ftp://）
//   - 空 Host
func validateURL(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid url: %w", err)
	}

	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("unsupported scheme: %s", u.Scheme)
	}

	if u.Host == "" {
		return fmt.Errorf("empty host")
	}

	return nil
}
