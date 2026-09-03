package cnhnb

import (
	"sort"
)

// cnhnbProvinceIDs 是惠农网「地区」筛选的省份 ID 映射（短名 → ID）。
//
// 数据来源：惠农网行情页「地区」下拉（2026-08 抓取，见 testdata/cnhnb-lajiao.html）。
// 注意该站点的省份 ID 并非连续编号——缺 1/2/9/22，且直辖市落在 45081~45084 段、
// 台湾/香港/澳门落在 45085~45087 段。因此只能显式写死，不能按省份序号推算。
var cnhnbProvinceIDs = map[string]string{
	"河北": "3", "山西": "4", "内蒙古": "5", "辽宁": "6",
	"吉林": "7", "黑龙江": "8", "江苏": "10", "浙江": "11",
	"安徽": "12", "福建": "13", "江西": "14", "山东": "15",
	"河南": "16", "湖北": "17", "湖南": "18", "广东": "19",
	"广西": "20", "海南": "21", "四川": "23", "贵州": "24",
	"云南": "25", "西藏": "26", "陕西": "27", "甘肃": "28",
	"青海": "29", "宁夏": "30", "新疆": "31",
	"北京": "45081", "天津": "45082", "上海": "45083", "重庆": "45084",
	"台湾": "45085", "香港": "45086", "澳门": "45087",
}

// Name 返回站点标识，用于 CLI 的 --site 筛选与日志。
func (e *CnhnbHangqingExtractor) Name() string { return "cnhnb" }

// ProvinceURL 返回惠农网默认大类（辣椒）在该省份的行情 URL。
//
// province 可为省份简称或官方全称，统一经 geo.Canonical 归一化后查表；
// 站点不覆盖该省份时返回 ok=false。URL 构造逻辑统一委托给 BuildURL，
// 避免在多个地方重复拼接格式串。
func (e *CnhnbHangqingExtractor) ProvinceURL(province string) (string, bool) {
	url, err := e.BuildURL(cnhnbDefaultCategory, province)
	return url, err == nil
}

// Provinces 返回惠农网支持遍历的省份短名列表（按名称排序，顺序稳定）。
//
// 它是「爬全国各省」的遍历来源——本映射表的键就是该站点的覆盖范围。
func (e *CnhnbHangqingExtractor) Provinces() []string {
	names := make([]string, 0, len(cnhnbProvinceIDs))
	for name := range cnhnbProvinceIDs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
