package roujiaosuo

import (
	"fmt"
	"net/url"
	"sort"
	"strings"
)

// roujiaosuoCategoryIDs 是肉交所「中文分类名 → catid」映射（顶级分类 + 子分类）。
//
// 数据来源：肉交所商城搜索页的分类下拉，为服务端渲染——顶级分类在首次页面
// 静态输出，子分类在 `search.php?catid=<顶级ID>` 的响应里逐级渲染（2026-09 抓取）。
//
// 注意：少数名称在多个顶级分类下重复出现但 catid 不同（如「预制调理」在
// 猪/牛/羊/鸡/鸭/水产/马 7 类下各有独立 ID），无法靠名称唯一确定，故不收录；
// 这类输入会落入 BuildURL 的 kw 关键词搜索兜底，仍然可用。
var roujiaosuoCategoryIDs = map[string]string{
	// 顶级分类
	"猪产品": "2293", "牛产品": "2237", "羊产品": "2295", "鸡产品": "2358",
	"鸭产品": "2297", "水产品": "2374", "马产品": "2460", "其它肉类": "2388",

	// 猪产品
	"猪段类": "2346", "猪肘类": "2351", "猪骨类": "2355", "猪精肉": "2344",
	"猪油膘": "2345", "猪头": "2781", "猪蹄": "2782", "猪肋排": "2796",
	"猪腹肉": "2797", "猪副产": "2780",

	// 牛产品
	"件套": "2807", "带骨肉类": "2783", "牛骨类": "2275", "牛腱": "2439",
	"牛腩": "2660", "三趴一霖": "2784", "胸肉": "2243", "前后躯": "2786",
	"牛前牛后": "2787", "牛碎肉": "2267", "牛脖肉": "2665", "牛肩类": "2458",
	"小米龙": "2662", "西冷": "2445", "牛眼肉": "2443", "牛柳": "2663",
	"肥牛": "2268", "上脑": "2791", "板腱": "2792", "嫩肩": "2793",
	"牛肋条": "2794", "牛排": "2795", "副产品": "2785",

	// 羊产品
	"羊酮体": "2304", "三六分体": "2788", "前四分体": "2789", "羊排": "2303",
	"羊腿类": "2302", "羊骨类": "2313", "去骨羊肉": "2301", "羊副产品": "2790",
	"熟羊肉": "2799",

	// 鸡产品
	"白条鸡": "2359", "三黄鸡": "2360", "鸡头": "2361", "鸡脖": "2362",
	"鸡架": "2363", "鸡腿": "2364", "鸡爪": "2365", "鸡胸肉": "2366",
	"鸡翅": "2367", "鸡心": "2368", "鸡肝": "2369", "鸡肫": "2370",
	"鸡骨": "2371", "鸡叉骨": "2372", "腹膜肉": "2387", "鸡肠": "2432",
	"鸡皮": "2434", "鸡副产": "2798", "乌鸡": "2856",

	// 鸭产品
	"鸭头": "2317", "鸭脖": "2318", "白条鸭": "2319", "半片鸭": "2320",
	"鸭翅": "2321", "鸭胸肉": "2322", "鸭腿": "2323", "鸭掌": "2324",
	"鸭心": "2325", "鸭肫": "2326", "鸭肝": "2328", "鸭肠": "2329",
	"鸭气管": "2330", "鸭舌": "2331", "鸭皮": "2332", "鸭锁骨": "2333",
	"鸭壳": "2334", "鸭软骨": "2335", "鸭精肉": "2336", "鸭天堂": "2391",

	// 水产品
	"鱿鱼": "2375", "带鱼": "2376", "虾仁": "2377", "虾类": "2378",
	"鱼类": "2380", "蟹类": "2383", "螺类": "2390", "贝类": "2400",
	"其他类": "2405", "海鲜串类": "2408",

	// 马产品
	"四/五分体": "2754", "其他分体": "2755", "马头": "2756", "脖子": "2757",
	"前腿": "2758", "排/腩": "2759", "后腿": "2760", "腱子": "2761",
	"三扒一霖": "2762", "内脏": "2763",

	// 其它肉类
	"鹿产品": "2389", "驴产品": "2401", "兔产品": "2402", "虫产品": "2406",
	"鹅产品": "2459",
}

// BuildURL 构造肉交所商城搜索 URL，category 可为已知分类名或任意中文关键词。
//
// 命中 roujiaosuoCategoryIDs → 用 catid 精确筛选；否则 → 用 kw 关键词搜索，
// 即「模仿人类在搜索框输入关键词」。province 为省份简称/官方全称，空串=全部仓库。
func (e *RoujiaosuoMallExtractor) BuildURL(category, province string) (string, error) {
	category = strings.TrimSpace(category)
	if category == "" {
		return "", fmt.Errorf("品种/关键词不能为空")
	}

	warehouseID := "0" // 0 = 全部仓库
	if province != "" {
		id, ok := roujiaosuoWarehouseID(province) // 内部已做 geo.Canonical 归一化
		if !ok {
			return "", fmt.Errorf("未知省份 %q", province)
		}
		warehouseID = id
	}

	if catID, ok := roujiaosuoCategoryIDs[category]; ok {
		return fmt.Sprintf("https://www.roujiaosuo.com/mall/search.php?catid=%s&chandi=0&cangku=%s&minprice=0&maxprice=0", catID, warehouseID), nil
	}
	return fmt.Sprintf("https://www.roujiaosuo.com/mall/search.php?kw=%s&chandi=0&cangku=%s&minprice=0&maxprice=0", url.QueryEscape(category), warehouseID), nil
}

// SearchCategories 按子串模糊匹配分类名（顶级 + 子分类），返回命中的名称列表。
//
// 只匹配已收录的分类表；不在表内的任意关键词（如"五花肉"）由 BuildURL 走 kw 搜索。
func (e *RoujiaosuoMallExtractor) SearchCategories(query string) []string {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil
	}
	var hits []string
	for name := range roujiaosuoCategoryIDs {
		if strings.Contains(name, query) {
			hits = append(hits, name)
		}
	}
	sort.Strings(hits)
	return hits
}

// AllCategories 返回肉交所收录的全部分类名（排序后）。
func (e *RoujiaosuoMallExtractor) AllCategories() []string {
	names := make([]string, 0, len(roujiaosuoCategoryIDs))
	for name := range roujiaosuoCategoryIDs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
