package portfolio

import (
	"math"
	"sort"
	"strings"

	"github.com/shopspring/decimal"
)

const TreemapMaxTiles = 10

const TreemapAspectRatio = 2.4

const (
	HeatmapTierNeutral = "neutral"
	HeatmapTierFlat    = "flat"
	HeatmapTierPos1    = "pos-1"
	HeatmapTierPos2    = "pos-2"
	HeatmapTierPos3    = "pos-3"
	HeatmapTierNeg1    = "neg-1"
	HeatmapTierNeg2    = "neg-2"
	HeatmapTierNeg3    = "neg-3"
)

var (
	heatmapFlatThreshold = decimal.NewFromFloat(0.05)
	heatmapTier2Min      = decimal.NewFromInt(2)
	heatmapTier3Min      = decimal.NewFromInt(5)
)

func HeatmapTierForChange(change *decimal.Decimal) string {
	if change == nil {
		return HeatmapTierNeutral
	}
	abs := change.Abs()
	if abs.LessThan(heatmapFlatThreshold) {
		return HeatmapTierFlat
	}
	if change.GreaterThan(decZero) {
		switch {
		case change.GreaterThanOrEqual(heatmapTier3Min):
			return HeatmapTierPos3
		case change.GreaterThanOrEqual(heatmapTier2Min):
			return HeatmapTierPos2
		default:
			return HeatmapTierPos1
		}
	}
	switch {
	case abs.GreaterThanOrEqual(heatmapTier3Min):
		return HeatmapTierNeg3
	case abs.GreaterThanOrEqual(heatmapTier2Min):
		return HeatmapTierNeg2
	default:
		return HeatmapTierNeg1
	}
}

var PaletteTokens = []string{
	"--color-series-indigo",
	"--color-series-celadon",
	"--color-series-ochre",
	"--color-series-slate",
	"--color-series-plum",
	"--color-series-terracotta",
}

var investmentColorTokens = []string{
	"--color-series-indigo",
	"--color-series-indigo-2",
	"--color-series-indigo-3",
	"--color-series-indigo-4",
	"--color-series-indigo-5",
	"--color-series-indigo-6",
	"--color-series-indigo-7",
	"--color-series-indigo-8",
}

var bondColorTokens = []string{
	"--color-series-plum",
	"--color-series-plum-2",
	"--color-series-plum-3",
}

var cashColorTokens = []string{
	"--color-series-ochre",
	"--color-series-ochre-2",
	"--color-series-ochre-3",
}

var currencyColorTokens = map[string]string{
	"PLN": "--color-series-ochre",
	"USD": "--color-series-indigo",
	"EUR": "--color-series-celadon",
}

var wrapperColorTokens = map[string]string{
	"STANDARD": "--color-series-indigo",
	"IKE":      "--color-series-celadon",
	"IKZE":     "--color-series-ochre",
	"OKI":      "--color-series-plum",
}

var allocationFallbackTokens = []string{
	"--color-series-slate",
	"--color-series-terracotta",
	"--color-series-plum-2",
	"--color-series-ochre-2",
	"--color-series-indigo-5",
}

func allocationFallbackColor(key string) string {
	h := 0
	for i := 0; i < len(key); i++ {
		h = (h*31 + int(key[i])) % len(allocationFallbackTokens)
	}
	if h < 0 {
		h = -h
	}
	return allocationFallbackTokens[h]
}

func currencyColorToken(code string) string {
	if tok, ok := currencyColorTokens[code]; ok {
		return tok
	}
	return allocationFallbackColor(code)
}

func wrapperColorToken(wrapper string) string {
	if tok, ok := wrapperColorTokens[wrapper]; ok {
		return tok
	}
	return allocationFallbackColor(wrapper)
}

func normalizeAllocationWrapper(raw string) string {
	w := strings.ToUpper(strings.TrimSpace(raw))
	if taxWrappers[w] {
		return w
	}
	return "STANDARD"
}

func normalizeAllocationCurrency(raw string) string {
	c := strings.ToUpper(strings.TrimSpace(raw))
	if c == "" {
		return "PLN"
	}
	return c
}

type rawTreemapItem struct {
	id            string
	label         string
	subtitle      string
	category      AssetCategory
	categoryLabel string
	value         decimal.Decimal
	href          string
	colorToken    string
	paletteIndex  int
	change1MPct   *decimal.Decimal
	groupedCount  int
	lotCount      int
}

func groupTreemapTail(sortedItems []rawTreemapItem, maxTiles int) []rawTreemapItem {
	if maxTiles < 2 || len(sortedItems) <= maxTiles {
		out := make([]rawTreemapItem, len(sortedItems))
		copy(out, sortedItems)
		return out
	}
	head := append([]rawTreemapItem{}, sortedItems[:maxTiles-1]...)
	tail := sortedItems[maxTiles-1:]
	tailValue := decZero
	catTotals := map[AssetCategory]decimal.Decimal{}
	catOrder := []AssetCategory{}
	for _, item := range tail {
		tailValue = tailValue.Add(item.value)
		if _, seen := catTotals[item.category]; !seen {
			catOrder = append(catOrder, item.category)
		}
		catTotals[item.category] = catTotals[item.category].Add(item.value)
	}
	dominant := catOrder[0]
	for _, c := range catOrder[1:] {
		if catTotals[c].GreaterThan(catTotals[dominant]) {
			dominant = c
		}
	}
	meta := categoryMetaByID[dominant]
	names := make([]string, 0, len(tail))
	for _, item := range tail {
		names = append(names, item.label)
	}
	preview := strings.Join(names[:min(5, len(names))], ", ")
	if len(tail) > 5 {
		preview += "…"
	}
	other := rawTreemapItem{
		id: "treemap-other", label: "Other", subtitle: preview,
		category: dominant, categoryLabel: meta.label,
		value: quantizeMoney(tailValue), href: meta.href,
		colorToken: PaletteTokens[3], paletteIndex: 3, groupedCount: len(tail),
	}
	return append(head, other)
}

func paletteForCategory(cat AssetCategory) []string {
	switch cat {
	case CategoryBonds:
		return bondColorTokens
	case CategoryCash:
		return cashColorTokens
	default:
		return investmentColorTokens
	}
}

func assignCategoryShades(items []rawTreemapItem) []rawTreemapItem {
	counters := map[AssetCategory]int{}
	out := make([]rawTreemapItem, 0, len(items))
	for _, item := range items {
		if item.groupedCount > 1 {
			out = append(out, item)
			continue
		}
		shades := paletteForCategory(item.category)
		idx := counters[item.category]
		counters[item.category] = idx + 1
		shaded := item
		shaded.colorToken = shades[idx%len(shades)]
		shaded.paletteIndex = idx % len(shades)
		out = append(out, shaded)
	}
	return out
}

func worstFromStats(rowSum, maxArea, minArea, sideLength float64) float64 {
	if sideLength <= 0 || rowSum <= 0 {
		return math.Inf(1)
	}
	sideSq := sideLength * sideLength
	sumSq := rowSum * rowSum
	return math.Max((sideSq*maxArea)/sumSq, sumSq/(sideSq*minArea))
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

func layoutSquarifiedTreemap(items []rawTreemapItem, totalPositive decimal.Decimal) []TreemapTile {
	aspectRatio := TreemapAspectRatio
	positive := make([]rawTreemapItem, 0, len(items))
	for _, it := range items {
		if it.value.GreaterThan(decZero) {
			positive = append(positive, it)
		}
	}
	if len(positive) == 0 || totalPositive.LessThanOrEqual(decZero) {
		return []TreemapTile{}
	}
	sortedItems := append([]rawTreemapItem{}, positive...)
	sort.SliceStable(sortedItems, func(i, j int) bool {
		if !sortedItems[i].value.Equal(sortedItems[j].value) {
			return sortedItems[i].value.GreaterThan(sortedItems[j].value)
		}
		if li, lj := strings.ToLower(sortedItems[i].label), strings.ToLower(sortedItems[j].label); li != lj {
			return li < lj
		}
		return sortedItems[i].id < sortedItems[j].id
	})
	sortedItems = assignCategoryShades(groupTreemapTail(sortedItems, TreemapMaxTiles))

	totalFloat := 0.0
	for _, it := range sortedItems {
		v, _ := it.value.Float64()
		totalFloat += v
	}
	if totalFloat <= 0 {
		return []TreemapTile{}
	}
	virtualWidth := 100.0 * aspectRatio
	virtualHeight := 100.0
	totalArea := virtualWidth * virtualHeight
	areas := make([]float64, len(sortedItems))
	for i, it := range sortedItems {
		v, _ := it.value.Float64()
		areas[i] = v / totalFloat * totalArea
	}

	rx, ry, rw, rh := 0.0, 0.0, virtualWidth, virtualHeight
	placed := []TreemapTile{}
	idx := 0
	n := len(sortedItems)
	for idx < n && rw > 0 && rh > 0 {
		shortSide := math.Min(rw, rh)
		rowIndices := []int{idx}
		rowSum, rowMax, rowMin := areas[idx], areas[idx], areas[idx]
		idx++
		for idx < n {
			curWorst := worstFromStats(rowSum, rowMax, rowMin, shortSide)
			a := areas[idx]
			nextWorst := worstFromStats(rowSum+a, math.Max(rowMax, a), math.Min(rowMin, a), shortSide)
			if nextWorst <= curWorst {
				rowIndices = append(rowIndices, idx)
				rowSum += a
				if a > rowMax {
					rowMax = a
				}
				if a < rowMin {
					rowMin = a
				}
				idx++
			} else {
				break
			}
		}
		isLastStrip := idx == n
		if rw >= rh {
			stripW := rw
			if !isLastStrip && rh > 0 {
				stripW = math.Min(rw, rowSum/rh)
			}
			cursorY := ry
			for pos, itemI := range rowIndices {
				tileH := 0.0
				if stripW > 0 {
					tileH = areas[itemI] / stripW
				}
				if pos == len(rowIndices)-1 {
					tileH = math.Max(0, (ry+rh)-cursorY)
				}
				raw := sortedItems[itemI]
				placed = append(placed, TreemapTile{
					ID: raw.id, Label: raw.label, Subtitle: raw.subtitle,
					Category: raw.category, CategoryLabel: raw.categoryLabel,
					Value: raw.value, WeightPct: quantizePct(raw.value.Div(totalPositive).Mul(decHundred)),
					Href: raw.href, ColorToken: raw.colorToken, PaletteIndex: raw.paletteIndex,
					Change1MPct: raw.change1MPct, HeatmapTier: HeatmapTierForChange(raw.change1MPct),
					X: round4(rx / aspectRatio), Y: round4(cursorY),
					Width: round4(stripW / aspectRatio), Height: round4(tileH),
					GroupedCount: raw.groupedCount, LotCount: raw.lotCount,
				})
				cursorY += tileH
			}
			rx += stripW
			if rw -= stripW; rw < 0 {
				rw = 0
			}
		} else {
			stripH := rh
			if !isLastStrip && rw > 0 {
				stripH = math.Min(rh, rowSum/rw)
			}
			cursorX := rx
			for pos, itemI := range rowIndices {
				tileW := 0.0
				if stripH > 0 {
					tileW = areas[itemI] / stripH
				}
				if pos == len(rowIndices)-1 {
					tileW = math.Max(0, (rx+rw)-cursorX)
				}
				raw := sortedItems[itemI]
				placed = append(placed, TreemapTile{
					ID: raw.id, Label: raw.label, Subtitle: raw.subtitle,
					Category: raw.category, CategoryLabel: raw.categoryLabel,
					Value: raw.value, WeightPct: quantizePct(raw.value.Div(totalPositive).Mul(decHundred)),
					Href: raw.href, ColorToken: raw.colorToken, PaletteIndex: raw.paletteIndex,
					Change1MPct: raw.change1MPct, HeatmapTier: HeatmapTierForChange(raw.change1MPct),
					X: round4(cursorX / aspectRatio), Y: round4(ry),
					Width: round4(tileW / aspectRatio), Height: round4(stripH),
					GroupedCount: raw.groupedCount, LotCount: raw.lotCount,
				})
				cursorX += tileW
			}
			ry += stripH
			if rh -= stripH; rh < 0 {
				rh = 0
			}
		}
	}
	return placed
}
