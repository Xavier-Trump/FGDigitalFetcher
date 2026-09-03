package roujiaosuo

import (
	"fmt"
	"sort"

	"github.com/Xavier-Trump/FGDigitalFetcher/internal/geo"
)

// roujiaosuoWarehouseNames 是肉交所仓库（地区）ID → 名称映射。
//
// cangku 参数取值 0~34 连续编号，0 表示「全部」，1~34 为各省份/地区。
// 数据来源：肉交所商城搜索页「仓库地点」下拉（2026-08 抓取，见 testdata/roujiaosuo-tianjin.html）。
var roujiaosuoWarehouseNames = map[string]string{
	"0": "全部", "1": "北京", "2": "上海", "3": "天津", "4": "重庆",
	"5": "河北", "6": "山西", "7": "内蒙古", "8": "辽宁", "9": "吉林",
	"10": "黑龙江", "11": "江苏", "12": "浙江", "13": "安徽", "14": "福建",
	"15": "江西", "16": "山东", "17": "河南", "18": "湖北", "19": "湖南",
	"20": "广东", "21": "广西", "22": "海南", "23": "四川", "24": "贵州",
	"25": "云南", "26": "西藏", "27": "陕西", "28": "甘肃", "29": "青海",
	"30": "宁夏", "31": "新疆", "32": "台湾", "33": "香港", "34": "澳门",
}

// WarehouseName 把肉交所仓库 ID（cangku）映射为地区名。
//
// 未知 ID 返回 "仓库<id>"（如 "仓库99"）。提取结果里的 warehouse 字段、
// 以及全国遍历的 Provinces 都以本表为唯一数据源，避免两处维护。
func WarehouseName(id string) string {
	if name, ok := roujiaosuoWarehouseNames[id]; ok {
		return name
	}
	return "仓库" + id
}

// roujiaosuoWarehouseID 是 WarehouseName 的反查：地区短名 → 仓库 ID。
// 省份输入先经 geo.Canonical 归一化，因此全称（如"广西壮族自治区"）也能命中。
func roujiaosuoWarehouseID(name string) (string, bool) {
	name = geo.Canonical(name)
	for id, n := range roujiaosuoWarehouseNames {
		if n == name {
			return id, true
		}
	}
	return "", false
}

// Name 返回站点标识，用于 CLI 的 --site 筛选与日志。
func (e *RoujiaosuoMallExtractor) Name() string { return "roujiaosuo" }

// ProvinceURL 返回肉交所商城某仓库（省份）的搜索 URL。
//
// 商品分类 catid、产地 chandi 均固定为 0（不限）——肉交所的 catid 是
// JS 动态加载、离线不可得，故品种维度暂不支持，见 CategoryURLBuilder 的说明。
func (e *RoujiaosuoMallExtractor) ProvinceURL(province string) (string, bool) {
	id, ok := roujiaosuoWarehouseID(province)
	if !ok || id == "0" { // "0" 是「全部」，不是具体省份
		return "", false
	}
	return fmt.Sprintf("https://www.roujiaosuo.com/mall/search.php?catid=0&chandi=0&cangku=%s&minprice=0&maxprice=0", id), true
}

// Provinces 返回肉交所支持遍历的省份短名列表（排除「全部」，按名称排序）。
func (e *RoujiaosuoMallExtractor) Provinces() []string {
	names := make([]string, 0, len(roujiaosuoWarehouseNames)-1)
	for id, name := range roujiaosuoWarehouseNames {
		if id == "0" {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
