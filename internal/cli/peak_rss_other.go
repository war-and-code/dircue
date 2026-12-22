//go:build !darwin && !linux

package cli

func peakRSSBytes() int64 { return 0 }
