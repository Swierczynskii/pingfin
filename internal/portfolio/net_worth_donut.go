package portfolio

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/shopspring/decimal"
)

const (
	DonutViewboxSize = 240.0
	DonutOuterRadius = 104.0
	DonutInnerRadius = 66.0
)

func donutAnnularSectorPath(cx, cy, rOuter, rInner, startRad, endRad float64) string {
	sweep := endRad - startRad
	if sweep >= (2.0*math.Pi - 1e-4) {
		return fmt.Sprintf(
			"M %.2f %.2f A %.2f %.2f 0 1 1 %.2f %.2f A %.2f %.2f 0 1 1 %.2f %.2f Z "+
				"M %.2f %.2f A %.2f %.2f 0 1 0 %.2f %.2f A %.2f %.2f 0 1 0 %.2f %.2f Z",
			cx, cy-rOuter, rOuter, rOuter, cx, cy+rOuter, rOuter, rOuter, cx, cy-rOuter,
			cx, cy-rInner, rInner, rInner, cx, cy+rInner, rInner, rInner, cx, cy-rInner)
	}
	ox1 := cx + rOuter*math.Cos(startRad)
	oy1 := cy + rOuter*math.Sin(startRad)
	ox2 := cx + rOuter*math.Cos(endRad)
	oy2 := cy + rOuter*math.Sin(endRad)
	ix2 := cx + rInner*math.Cos(endRad)
	iy2 := cy + rInner*math.Sin(endRad)
	ix1 := cx + rInner*math.Cos(startRad)
	iy1 := cy + rInner*math.Sin(startRad)
	largeArc := 0
	if sweep > math.Pi {
		largeArc = 1
	}
	return fmt.Sprintf(
		"M %.2f %.2f A %.2f %.2f 0 %d 1 %.2f %.2f L %.2f %.2f A %.2f %.2f 0 %d 0 %.2f %.2f Z",
		ox1, oy1, rOuter, rOuter, largeArc, ox2, oy2, ix2, iy2, rInner, rInner, largeArc, ix1, iy1)
}

func orderTilesForDonut(tiles []TreemapTile) []TreemapTile {
	other := []TreemapTile{}
	byCategory := map[AssetCategory][]TreemapTile{}
	catTotals := map[AssetCategory]decimal.Decimal{}
	for _, tile := range tiles {
		if tile.GroupedCount > 1 {
			other = append(other, tile)
			continue
		}
		byCategory[tile.Category] = append(byCategory[tile.Category], tile)
		catTotals[tile.Category] = catTotals[tile.Category].Add(tile.Value)
	}
	cats := make([]AssetCategory, 0, len(byCategory))
	for c := range byCategory {
		cats = append(cats, c)
	}
	sort.Slice(cats, func(i, j int) bool {
		if !catTotals[cats[i]].Equal(catTotals[cats[j]]) {
			return catTotals[cats[i]].GreaterThan(catTotals[cats[j]])
		}
		return cats[i] < cats[j]
	})
	ordered := make([]TreemapTile, 0, len(tiles))
	for _, cat := range cats {
		group := append([]TreemapTile{}, byCategory[cat]...)
		sort.SliceStable(group, func(i, j int) bool {
			if !group[i].Value.Equal(group[j].Value) {
				return group[i].Value.GreaterThan(group[j].Value)
			}
			if li, lj := strings.ToLower(group[i].Label), strings.ToLower(group[j].Label); li != lj {
				return li < lj
			}
			return group[i].ID < group[j].ID
		})
		ordered = append(ordered, group...)
	}
	return append(ordered, other...)
}

func buildDonutSlices(tiles []TreemapTile) []DonutSlice {
	if len(tiles) == 0 {
		return []DonutSlice{}
	}
	ordered := orderTilesForDonut(tiles)
	totalFloat := 0.0
	for _, t := range ordered {
		v, _ := t.Value.Float64()
		totalFloat += v
	}
	if totalFloat <= 0 {
		return []DonutSlice{}
	}
	cx, cy := DonutViewboxSize/2.0, DonutViewboxSize/2.0
	startOffset := -math.Pi / 2.0
	twoPi := 2.0 * math.Pi
	slices := make([]DonutSlice, 0, len(ordered))
	cumFraction := 0.0
	for idx, tile := range ordered {
		v, _ := tile.Value.Float64()
		fraction := v / totalFloat
		nextFraction := cumFraction + fraction
		if idx == len(ordered)-1 {
			nextFraction = 1.0
		} else if nextFraction > 1.0 {
			nextFraction = 1.0
		}
		startRad := startOffset + cumFraction*twoPi
		endRad := startOffset + nextFraction*twoPi
		slices = append(slices, DonutSlice{
			ID: tile.ID, Label: tile.Label, Subtitle: tile.Subtitle,
			Category: tile.Category, CategoryLabel: tile.CategoryLabel,
			Value: tile.Value, WeightPct: tile.WeightPct, Href: tile.Href, ColorToken: tile.ColorToken,
			PathD:         donutAnnularSectorPath(cx, cy, DonutOuterRadius, DonutInnerRadius, startRad, endRad),
			StartAngleDeg: round4(cumFraction * 360.0),
			EndAngleDeg:   round4(nextFraction * 360.0),
			GroupedCount:  tile.GroupedCount,
			LotCount:      tile.LotCount,
		})
		cumFraction = nextFraction
	}
	return slices
}

type allocationEntry struct {
	id         string
	label      string
	href       string
	colorToken string
	value      decimal.Decimal
}

func buildAllocationSlices(entries []allocationEntry, weightDenom decimal.Decimal) []AllocationSlice {
	positive := make([]allocationEntry, 0, len(entries))
	for _, e := range entries {
		if e.value.GreaterThan(decZero) {
			positive = append(positive, e)
		}
	}
	if len(positive) == 0 {
		return []AllocationSlice{}
	}
	sort.SliceStable(positive, func(i, j int) bool {
		if !positive[i].value.Equal(positive[j].value) {
			return positive[i].value.GreaterThan(positive[j].value)
		}
		if li, lj := strings.ToLower(positive[i].label), strings.ToLower(positive[j].label); li != lj {
			return li < lj
		}
		return positive[i].id < positive[j].id
	})
	totalFloat := 0.0
	for _, e := range positive {
		v, _ := e.value.Float64()
		totalFloat += v
	}
	if totalFloat <= 0 {
		return []AllocationSlice{}
	}
	cx, cy := DonutViewboxSize/2.0, DonutViewboxSize/2.0
	startOffset := -math.Pi / 2.0
	twoPi := 2.0 * math.Pi
	out := make([]AllocationSlice, 0, len(positive))
	cumFraction := 0.0
	for idx, e := range positive {
		v, _ := e.value.Float64()
		fraction := v / totalFloat
		nextFraction := cumFraction + fraction
		if idx == len(positive)-1 || nextFraction > 1.0 {
			nextFraction = 1.0
		}
		startRad := startOffset + cumFraction*twoPi
		endRad := startOffset + nextFraction*twoPi
		weight := quantizePct(decZero)
		if weightDenom.GreaterThan(decZero) {
			weight = quantizePct(e.value.Div(weightDenom).Mul(decHundred))
		}
		out = append(out, AllocationSlice{
			ID: e.id, Label: e.label, Value: e.value, WeightPct: weight,
			Href: e.href, ColorToken: e.colorToken,
			PathD:         donutAnnularSectorPath(cx, cy, DonutOuterRadius, DonutInnerRadius, startRad, endRad),
			StartAngleDeg: round4(cumFraction * 360.0),
			EndAngleDeg:   round4(nextFraction * 360.0),
		})
		cumFraction = nextFraction
	}
	return out
}
