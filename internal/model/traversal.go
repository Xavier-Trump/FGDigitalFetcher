package model

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// Traversal 的零值保留单页抓取。上限按每个起始 URL 分别计算。
type Traversal struct {
	MaxPages   int `json:"max_pages,omitempty"`
	MaxDetails int `json:"max_details,omitempty"`
}

func (v Traversal) Enabled() bool { return v.MaxPages > 1 || v.MaxDetails > 0 }
func (v Traversal) Validate(rawURL string, fields []string) error {
	if v.MaxPages < 0 || v.MaxPages > 100 || v.MaxDetails < 0 || v.MaxDetails > 100 {
		return fmt.Errorf("max_pages and max_details must be between 0 and 100")
	}
	if !v.Enabled() {
		return nil
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Port() != "" || (strings.ToLower(u.Host) != "www.roujiaosuo.com" && strings.ToLower(u.Host) != "roujiaosuo.com") || u.Path != "/mall/search.php" {
		return fmt.Errorf("traversal requires a roujiaosuo mall search URL")
	}
	if !slices.Contains(fields, "item_list") {
		return fmt.Errorf("traversal requires item_list")
	}
	return nil
}
