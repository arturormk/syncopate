package ui

import "github.com/arturormk/syncopate/internal/engine"

// Cell is the state of one block of the map.
type Cell byte

const (
	Todo   Cell = iota // still missing in the destination
	Before             // there when this run started
	Now                // copied by this run
	Head               // being copied
)

// Blocks divides the whole source, folder by folder in copying order, into n
// blocks of equal size. Within a folder what is done comes first: the blocks
// show how much of each folder is done, not which of its files.
func Blocks(groups []engine.Group, total int64, active string, n int) []Cell {
	cells := make([]Cell, n)
	if total <= 0 || n <= 0 {
		return cells
	}
	size := float64(total) / float64(n)
	var start float64 // where the folder begins
	i := 0
	for _, g := range groups {
		end := start + float64(g.Total)
		before := start + float64(g.Before())
		done := start + float64(g.Done())
		for ; i < n; i++ {
			mid := (float64(i) + 0.5) * size
			if mid >= end && i < n-1 {
				break
			}
			switch {
			case mid < before:
				cells[i] = Before
			case mid < done:
				cells[i] = Now
			}
		}
		if g.Name == active && g.Done() < g.Total {
			if h := int(done / size); h < n {
				cells[h] = Head
			}
		}
		start = end
	}
	return cells
}
