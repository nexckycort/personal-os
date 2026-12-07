package system

import "sort"

func sortDisks(d []DiskIO) { sort.Slice(d, func(i, j int) bool { return d[i].Device < d[j].Device }) }
func sortNet(n []NetIO) {
	sort.Slice(n, func(i, j int) bool { return n[i].Interface < n[j].Interface })
}
