package goprofile

import (
	"bytes"
	"fmt"
	"runtime/pprof"
	"sort"
	"strings"

	"github.com/google/pprof/profile"
)

type WaitStack struct {
	Kind  string `json:"kind"`
	Stack string `json:"stack"`
	Count int64  `json:"count"`
	Delay int64  `json:"delay"`
}

func waitProfile(name string) (*profile.Profile, error) {
	var output bytes.Buffer
	if err := pprof.Lookup(name).WriteTo(&limitedWriter{target: &output, remaining: 2 << 20}, 0); err != nil {
		return nil, err
	}
	return profile.ParseData(output.Bytes())
}

func waitProfileDelta(kind string, before, after *profile.Profile) []WaitStack {
	stacks := make(map[string]WaitStack)
	add := func(snapshot *profile.Profile, multiplier int64) {
		countIndex, delayIndex := -1, -1
		for index, sampleType := range snapshot.SampleType {
			switch sampleType.Type {
			case "contentions":
				countIndex = index
			case "delay":
				delayIndex = index
			}
		}
		if countIndex < 0 || delayIndex < 0 {
			return
		}
		for _, sample := range snapshot.Sample {
			var stack strings.Builder
			for _, location := range sample.Location {
				for _, line := range location.Line {
					if line.Function != nil {
						fmt.Fprintf(&stack, "%s · %s:%d\n", line.Function.Name, line.Function.Filename, line.Line)
					}
				}
			}
			key := stack.String()
			row := stacks[key]
			row.Kind, row.Stack = kind, key
			row.Count += multiplier * sample.Value[countIndex]
			row.Delay += multiplier * sample.Value[delayIndex]
			stacks[key] = row
		}
	}
	add(before, -1)
	add(after, 1)
	rows := make([]WaitStack, 0, len(stacks))
	for _, row := range stacks {
		if row.Count > 0 || row.Delay > 0 {
			rows = append(rows, row)
		}
	}
	sort.Slice(rows, func(left, right int) bool {
		if rows[left].Delay != rows[right].Delay {
			return rows[left].Delay > rows[right].Delay
		}
		return rows[left].Stack < rows[right].Stack
	})
	return rows
}

func goroutinePage(dump string, page int) (string, bool) {
	const pageBytes = 56 << 10
	if page < 0 {
		return "", false
	}
	for len(dump) > pageBytes {
		end := strings.LastIndex(dump[:pageBytes], "\n\n")
		if end < 0 {
			end = strings.LastIndexByte(dump[:pageBytes], '\n')
		}
		if end < 0 {
			end = pageBytes - 1
		}
		if page == 0 {
			return dump[:end+1], true
		}
		dump = dump[end+1:]
		page--
	}
	if page == 0 {
		return dump, false
	}
	return "", false
}
