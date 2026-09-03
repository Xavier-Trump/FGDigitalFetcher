package extractor

import "sync"

// registry 是全局的 Extractor 注册表。
// 所有站点 Extractor 在 init() 中通过 Register 自动注册到这里。
var registry = struct {
	mu    sync.RWMutex
	items []Extractor
}{}

// Register 向全局注册表添加一个 Extractor。
// 通常在包的 init() 函数中调用，线程安全。
func Register(ext Extractor) {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	registry.items = append(registry.items, ext)
}

// Match 遍历注册表，返回第一个匹配该 URL 的 Extractor。
// 没有匹配项时返回 nil。
func Match(rawURL string) Extractor {
	registry.mu.RLock()
	defer registry.mu.RUnlock()
	for _, ext := range registry.items {
		if ext.Match(rawURL) {
			return ext
		}
	}
	return nil
}

// All 返回所有已注册的 Extractor（按注册顺序的副本）。
//
// 供驱动层（如「爬全国各省」的遍历入口）枚举全部站点，再用类型断言探测
// 各站点实现的可选能力（ProvinceURLBuilder / CategoryURLBuilder 等）。
// 返回的是副本，调用方可安全地反复遍历。
func All() []Extractor {
	registry.mu.RLock()
	defer registry.mu.RUnlock()
	out := make([]Extractor, len(registry.items))
	copy(out, registry.items)
	return out
}
