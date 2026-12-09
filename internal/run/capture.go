package run

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/column/hopper/internal/validate"
)

// MaxCaptureBytes bounds the JSON output a capture reads.
const MaxCaptureBytes = 32 << 20

var captureKey = regexp.MustCompile(`^[A-Za-z0-9_-]+`)

type pathSegment struct {
	key   string
	index int
}

// parseCapturePath reads a dot path such as .update.id or .clusters[0].name:
// keys of letters, digits, _ and -, and list indexes in brackets.
func parseCapturePath(path string) ([]pathSegment, error) {
	if !strings.HasPrefix(path, ".") {
		return nil, validate.Errorf("the path %q must start with a dot, like .update.id", path)
	}
	var segs []pathSegment
	for rest := path; rest != ""; {
		switch rest[0] {
		case '.':
			key := captureKey.FindString(rest[1:])
			if key == "" {
				return nil, validate.Errorf("the path %q has a dot with no key after it; keys are letters, digits, _ and -", path)
			}
			segs = append(segs, pathSegment{key: key, index: -1})
			rest = rest[1+len(key):]
		case '[':
			end := strings.IndexByte(rest, ']')
			index, err := strconv.Atoi(rest[1:max(end, 1)])
			if end < 0 || err != nil || index < 0 || strings.ContainsAny(rest[1:end], "+-") {
				return nil, validate.Errorf("the path %q has a bracket that is not a list index like [0]", path)
			}
			segs = append(segs, pathSegment{index: index})
			rest = rest[end+1:]
		default:
			return nil, validate.Errorf("the path %q has %q where a .key or [index] should be", path, rest[:1])
		}
	}
	return segs, nil
}

// CaptureFromFile reads a step's JSON output from path and returns the value
// at each capture's dot path. A value must be a string, number or boolean
// that fits in an argument.
func CaptureFromFile(path string, capture map[string]string) (map[string]string, error) {
	if len(capture) == 0 {
		return map[string]string{}, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open output: %w", err)
	}
	defer f.Close()
	dec := json.NewDecoder(io.LimitReader(f, MaxCaptureBytes+1))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("the output is empty, cut short or over %d MB, so it cannot be read as JSON", MaxCaptureBytes>>20)
		}
		return nil, fmt.Errorf("the output is not JSON: %w", err)
	}
	values := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(capture)) {
		value, err := captureValue(doc, capture[name])
		if err != nil {
			return nil, fmt.Errorf("capture %s: %w", name, err)
		}
		values[name] = value
	}
	return values, nil
}

func captureValue(doc any, path string) (string, error) {
	segs, err := parseCapturePath(path)
	if err != nil {
		return "", err
	}
	at := doc
	for _, seg := range segs {
		switch node := at.(type) {
		case map[string]any:
			v, ok := node[seg.key]
			if seg.index >= 0 || !ok {
				return "", fmt.Errorf("%s is not in the output", path)
			}
			at = v
		case []any:
			if seg.index < 0 || seg.index >= len(node) {
				return "", fmt.Errorf("%s is not in the output; a list on the way has %d items", path, len(node))
			}
			at = node[seg.index]
		default:
			return "", fmt.Errorf("%s is not in the output", path)
		}
	}
	var value string
	switch v := at.(type) {
	case string:
		value = v
	case json.Number:
		value = v.String()
	case bool:
		value = strconv.FormatBool(v)
	case nil:
		return "", fmt.Errorf("%s is null", path)
	default:
		return "", fmt.Errorf("%s is a list or an object, not a single value", path)
	}
	if strings.ContainsFunc(value, unicode.IsControl) {
		return "", fmt.Errorf("%s contains a control character", path)
	}
	if len(value) > ArgByteLimit {
		return "", fmt.Errorf("%s is %d bytes; an argument's limit is %d", path, len(value), ArgByteLimit)
	}
	return value, nil
}
