package cnhnb

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/geo"
)

// cnhnbCateLajiao 是惠农网「辣椒」大类的品类 ID。
// 辣椒子品种（朝天椒、彩椒等）共用该大类 ID，仅子类 ID 不同。
const cnhnbCateLajiao = "2000586"

// cnhnbDefaultCategory 是惠农网默认抓取的大类名。
// 未显式指定品种时（如 --all-provinces 不带 --category）按辣椒处理。
const cnhnbDefaultCategory = "辣椒"

// cnhnbCategory 描述惠农网的一个品类：大类 ID + 子类 ID + 品类路由。
type cnhnbCategory struct {
	cateID    string // 大类 ID；空表示暂缺，此时只能走 slug 全国页、无法按省筛选
	subCateID string // 子类 ID（"0" 表示大类本身，不限子品种）
	slug      string // 品类路由（全国页 /hangqing/<slug>/）；子品种为空
}

// cnhnbCategories 是惠农网「品种中文名 → 品类」映射。
//
// 覆盖行情大厅全部 63 个顶级品类 + 辣椒 29 个子品种。URL 有两种形态：
//
//   - 全国页：/hangqing/<slug>/（顶级品类均有独立路由）
//   - 筛选页：/hangqing/cdlist-{cateID}-{subCateID}-{provinceID}-0-0-1/
//
// 数据来源：行情大厅 /hangqing/ 品类导航 + 各品类页的 cdlist 链接（2026-09 抓取）。
//
// 注意：cateID 用于按省筛选，其中 41 个顶级品类因反爬限制暂未抓取到，标记为空串，
// 这些品类目前只能做全国搜索（slug 路由），不能按省筛选。
var cnhnbCategories = map[string]cnhnbCategory{
	// ── 顶级品类（63 个）──

	// 有 cateID（22 个，支持按省筛选）
	"中药材":  {"2003200", "0", "zyc"},
	"农业服务": {"2003203", "0", "nyfw"},
	"农副加工": {"2003195", "0", "nfjg"},
	"农工服务": {"2003204", "0", "ngfw"},
	"农技服务": {"2005153", "0", "nongjifuwu"},
	"农资农机": {"2003199", "0", "nznj"},
	"包装":   {"2003202", "0", "package"},
	"南瓜":   {"2001233", "0", "nangua"},
	"土地流转": {"2003201", "0", "tudi"},
	"土豆":   {"2001521", "0", "tudou"},
	"复合肥":  {"2003282", "0", "fuhf"},
	"大米":   {"2002033", "0", "dami"},
	"大蒜":   {"2000475", "0", "dasuan"},
	"大闸蟹":  {"2001438", "0", "dzxo"},
	"苹果":   {"2001636", "0", "pingguo"},
	"辣椒":   {cnhnbCateLajiao, "0", "lajiao"},
	"鲜玉米":  {"2002079", "0", "xyumi"},
	"鸡":    {"2001180", "0", "ji"},
	"鸡苗":   {"2001127", "0", "jimiao"},
	"鸡蛋":   {"2001093", "0", "jidan"},
	"鸭":    {"2001181", "0", "ya"},
	"黄精":   {"2001564", "0", "huangjing"},

	// cateID 暂缺（41 个，仅支持全国搜索）
	"干玉米":   {"", "0", "yumili"},
	"干菜":    {"", "0", "gancai"},
	"日用百货":  {"", "0", "rybh"},
	"有机肥":   {"", "0", "youjf"},
	"杀菌剂":   {"", "0", "sjj"},
	"杀虫剂":   {"", "0", "scj"},
	"板栗":    {"", "0", "banli"},
	"柑桔":    {"", "0", "ganju"},
	"柚子":    {"", "0", "youzi"},
	"核桃":    {"", "0", "hetaoo"},
	"桃树苗":   {"", "0", "taoshumiao"},
	"梨":     {"", "0", "liz"},
	"榴莲":    {"", "0", "liulian"},
	"水产":    {"", "0", "shuic"},
	"水果":    {"", "0", "sgzw"},
	"水溶肥":   {"", "0", "shuirf"},
	"淡水螺":   {"", "0", "dsl"},
	"猕猴桃":   {"", "0", "mihoutao"},
	"猪副产品":  {"", "0", "zhufuchan"},
	"生姜":    {"", "0", "shengjiang"},
	"百香果":   {"", "0", "bxg"},
	"石榴":    {"", "0", "shiliu"},
	"禽畜肉蛋":  {"", "0", "qcrd"},
	"种子种苗":  {"", "0", "zzzm"},
	"租赁服务":  {"", "0", "zlfw"},
	"粮油米面":  {"", "0", "lymm"},
	"糟渣类饲料": {"", "0", "zaozlsl"},
	"红薯":    {"", "0", "hongshu"},
	"经济作物":  {"", "0", "jingjizw"},
	"羊":     {"", "0", "yang"},
	"芋头":    {"", "0", "yutou"},
	"花椒":    {"", "0", "huajiao"},
	"花生":    {"", "0", "huasheng"},
	"苗木花草":  {"", "0", "mmhc"},
	"葡萄":    {"", "0", "putao"},
	"蔬菜":    {"", "0", "sczw"},
	"西瓜":    {"", "0", "xigua"},
	"西红柿":   {"", "0", "xhs"},
	"除草剂":   {"", "0", "chucj"},
	"鱼苗":    {"", "0", "yumiao"},
	"鲜枣":    {"", "0", "xianzao"},

	// ── 辣椒子品种（29 个，无独立路由，走 cdlist）──
	"薄皮椒":   {cnhnbCateLajiao, "604", ""},
	"彩椒":    {cnhnbCateLajiao, "755", ""},
	"草莓椒":   {cnhnbCateLajiao, "85529", ""},
	"朝天椒":   {cnhnbCateLajiao, "582", ""},
	"二荆条":   {cnhnbCateLajiao, "580", ""},
	"黄贡椒":   {cnhnbCateLajiao, "69323", ""},
	"航椒":    {cnhnbCateLajiao, "128015", ""},
	"杭椒":    {cnhnbCateLajiao, "751", ""},
	"黄皮椒":   {cnhnbCateLajiao, "616", ""},
	"红泡椒":   {cnhnbCateLajiao, "549", ""},
	"尖椒":    {cnhnbCateLajiao, "15765", ""},
	"螺丝椒":   {cnhnbCateLajiao, "581", ""},
	"美人椒":   {cnhnbCateLajiao, "571", ""},
	"牛角椒":   {cnhnbCateLajiao, "22727", ""},
	"青泡椒":   {cnhnbCateLajiao, "598", ""},
	"甜椒":    {cnhnbCateLajiao, "745", ""},
	"芜湖椒":   {cnhnbCateLajiao, "568", ""},
	"小黄椒":   {cnhnbCateLajiao, "125130", ""},
	"线椒":    {cnhnbCateLajiao, "569", ""},
	"湘辣":    {cnhnbCateLajiao, "128013", ""},
	"小辣椒":   {cnhnbCateLajiao, "128014", ""},
	"小米椒":   {cnhnbCateLajiao, "128012", ""},
	"湘研":    {cnhnbCateLajiao, "128016", ""},
	"艳红辣椒":  {cnhnbCateLajiao, "577", ""},
	"圆椒":    {cnhnbCateLajiao, "750", ""},
	"子弹头辣椒": {cnhnbCateLajiao, "546", ""},
	"紫椒":    {cnhnbCateLajiao, "26780", ""},
	"皱皮椒":   {cnhnbCateLajiao, "35890", ""},
	"珠子椒":   {cnhnbCateLajiao, "86880", ""},
}

// BuildURL 构造惠农网行情页 URL。
//
// category 为中文品种名（顶级品类或辣椒子品种）；province 为省份简称/官方全称，
// 传空串表示全国/不限。
//
// URL 策略：
//   - 有 cateID 的品类：一律用 cdlist 筛选页（全国=省份ID 0，按省=对应省份ID）
//   - 缺 cateID 的品类：只能用 slug 全国页；传省份会报错（提示暂不支持按省筛选）
func (e *CnhnbHangqingExtractor) BuildURL(category, province string) (string, error) {
	cat, ok := cnhnbCategories[category]
	if !ok {
		return "", fmt.Errorf("未知品种 %q（可用 SearchCategories 模糊查找）", category)
	}

	provinceID := "0" // 0 = 全国/不限
	if province != "" {
		id, ok := cnhnbProvinceIDs[geo.Canonical(province)]
		if !ok {
			return "", fmt.Errorf("未知省份 %q", province)
		}
		provinceID = id
	}

	// 缺大类 ID 的品类：只能走 slug 全国页，无法按省筛选
	if cat.cateID == "" {
		if provinceID != "0" {
			return "", fmt.Errorf("品种 %q 暂缺品类 ID，暂不支持按省筛选（仅支持全国搜索）", category)
		}
		return "https://www.cnhnb.com/hangqing/" + cat.slug + "/", nil
	}

	return fmt.Sprintf("https://www.cnhnb.com/hangqing/cdlist-%s-%s-%s-0-0-1/", cat.cateID, cat.subCateID, provinceID), nil
}

// SearchCategories 按子串模糊匹配品种中文名，返回命中的规范名列表（排序后）。
//
// 用于「中文搜索品种」：输入「椒」命中 辣椒/尖椒/彩椒…，输入「苹果」命中 苹果。
func (e *CnhnbHangqingExtractor) SearchCategories(query string) []string {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil
	}
	var hits []string
	for name := range cnhnbCategories {
		if strings.Contains(name, query) {
			hits = append(hits, name)
		}
	}
	sort.Strings(hits)
	return hits
}

// AllCategories 返回惠农网收录的全部品种名（排序后）。
func (e *CnhnbHangqingExtractor) AllCategories() []string {
	names := make([]string, 0, len(cnhnbCategories))
	for name := range cnhnbCategories {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
