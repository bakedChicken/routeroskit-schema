package decode

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/bakedChicken/routeros-schema/internal/npk"
)

type anchor struct {
	Arg     string `json:"arg"`  // "menu command argument"
	Path    string `json:"path"` // where in the argument's type: "" the argument itself, else e.g. "/alt0", "/u1", "/elem", "/t0", "/inner"
	Since   string `json:"since"`
	Until   string `json:"until"`
	Variant bool   `json:"variant"` // an alternative spelling of the class in the versions it covers: may differ from the class's other anchors
}

//go:embed anchors.json
var anchorsJSON []byte

var anchors map[string][]anchor

func init() {
	if err := json.Unmarshal(anchorsJSON, &anchors); err != nil {
		panic(err)
	}
}

type classKey struct {
	slot     bool // 7.26 on: distance from the end of the class word's own file
	keyValue uint64
}

type stepWord struct {
	path string
	word uint32
	ok   bool
}

func (decoder *Build) ckey(classWord uint32) classKey {
	if segment := decoder.memory.Seg(classWord); segment != nil {
		return classKey{true, segment.End() - uint64(classWord)}
	}
	return classKey{false, uint64(classWord)}
}

func (decoder *Build) class(recordAddr uint32) (uint32, string, bool) {
	classWord, ok := decoder.memory.U32(recordAddr)
	if !ok {
		return 0, "", false
	}
	kind := decoder.known[classWord]
	if kind == "" && len(decoder.classes) != 0 {
		kind = decoder.classes[decoder.ckey(classWord)]
	}
	return classWord, kind, true
}

func (decoder *Build) kindAt(recordAddr uint32) string {
	_, kind, _ := decoder.class(recordAddr)
	return kind
}

func (rule anchor) appliesTo(version npk.Version) (bool, error) {
	if rule.Since != "" {
		limit, err := npk.ParseVersion(rule.Since)
		if err != nil {
			return false, err
		}
		if version.Less(limit) {
			return false, nil
		}
	}
	if rule.Until != "" {
		limit, err := npk.ParseVersion(rule.Until)
		if err != nil {
			return false, err
		}
		if limit.Less(version) {
			return false, nil
		}
	}
	return true, nil
}

func (decoder *Build) anchorWord(an anchor, steps []stepWord) (uint32, bool) {
	if an.Path == "" {
		record, ok := decoder.args[an.Arg]
		if !ok {
			return 0, false
		}
		return decoder.memory.U32(record)
	}
	// When a nested path occurs more than once, its last record takes precedence.
	for _, step := range slices.Backward(steps) {
		if step.path == an.Path {
			return step.word, step.ok
		}
	}
	return 0, false
}

// Direct anchors identify the integer and matcher classes used to select the flag layout.
func (decoder *Build) applyDirectAnchors() error {
	decoder.classes = make(map[classKey]string)
	return decoder.applyAnchors(nil)
}

// Nested anchors can identify more classes after each traversal of the set/add arguments.
func (decoder *Build) applyNestedAnchors() error {
	args := slices.Sorted(maps.Keys(decoder.args))
	for round := 1; round < maxDepth; round++ {
		steps := make(map[string][]stepWord)
		for _, arg := range args {
			if isSetOrAdd(arg) {
				steps[arg] = decoder.steps(decoder.args[arg], "", 0, nil)
			}
		}
		before := len(decoder.classes)
		if err := decoder.applyAnchors(steps); err != nil {
			return err
		}
		if len(decoder.classes) == before {
			break
		}
	}
	return nil
}

func (decoder *Build) applyAnchors(steps map[string][]stepWord) error {
	for _, kind := range slices.Sorted(maps.Keys(anchors)) {
		got, variants := map[classKey]bool{}, map[classKey]bool{}
		for _, an := range anchors[kind] {
			applies, err := an.appliesTo(decoder.version)
			if err != nil {
				return err
			}
			if !applies {
				continue
			}
			classWord, found := decoder.anchorWord(an, steps[an.Arg])
			if !found {
				continue
			}
			if an.Variant {
				variants[decoder.ckey(classWord)] = true
			} else {
				got[decoder.ckey(classWord)] = true
			}
		}
		if len(got) > 1 {
			return fmt.Errorf("class %s: its anchors name %d different classes", kind, len(got))
		}
		for classID := range got {
			variants[classID] = true
		}
		for classID := range variants {
			if old, ok := decoder.classes[classID]; ok && old != kind {
				return fmt.Errorf("class %s: anchored to the class already named %s", kind, old)
			}
			decoder.classes[classID] = kind
		}
	}
	words := map[uint32]bool{}
	for _, rec := range decoder.args {
		if classWord, ok := decoder.memory.U32(rec); ok {
			words[classWord] = true
		}
	}
	for _, ss := range steps {
		for _, step := range ss {
			if step.ok {
				words[step.word] = true
			}
		}
	}

	decoder.known = map[uint32]string{}
	for classWord := range words {
		if kind, ok := decoder.classes[decoder.ckey(classWord)]; ok {
			decoder.known[classWord] = kind
		}
	}
	return nil
}

// steps lists the classes along an argument's type: (path, class word) for the argument and its parts.
func (decoder *Build) steps(recordAddr uint32, path string, depth int, out []stepWord) []stepWord {
	classWord, ok := decoder.memory.U32(recordAddr)
	out = append(out, stepWord{path, classWord, ok})
	if depth >= maxDepth {
		return out
	}
	switch decoder.kindAt(recordAddr) {
	case "choice":
		for index, alternativeAddr := range decoder.alternatives(recordAddr) {
			out = decoder.steps(alternativeAddr, fmt.Sprintf("%s/alt%d", path, index), depth+1, out)
		}
	case "union", "set":
		if arr, count, valid := decoder.array(recordAddr); valid {
			for index := range count {
				if elementAddr, ok := decoder.memory.U32(arr + 4*index); ok {
					out = decoder.steps(elementAddr, fmt.Sprintf("%s/u%d", path, index), depth+1, out)
				}
			}
		}
	case "list":
		if elementAddr, ok := decoder.listElement(recordAddr); ok {
			out = decoder.steps(elementAddr, path+"/elem", depth+1, out)
		}
	case "tuple":
		for index, pointerAddr := range decoder.tupleMembers(recordAddr) {
			if pointerAddr != 0 {
				out = decoder.steps(pointerAddr, fmt.Sprintf("%s/t%d", path, index), depth+1, out)
			}
		}
	case "matcher":
		for index, part := range decoder.matcherParts(recordAddr) {
			if part.literal == "" {
				out = decoder.steps(part.rec, fmt.Sprintf("%s/part%d", path, index), depth+1, out)
			}
		}
		if innerRecord, ok := decoder.matcherInner(recordAddr); ok {
			out = decoder.steps(innerRecord, path+"/inner", depth+1, out)
		}
	}
	return out
}

func isSetOrAdd(arg string) bool {
	parts := strings.SplitN(arg, " ", 3)
	return len(parts) == 3 && (parts[1] == "set" || parts[1] == "add")
}
