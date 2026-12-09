package validate

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

var ErrInvalid = errors.New("invalid input")

type Error struct {
	msg string
}

func (e *Error) Error() string { return e.msg }

func (e *Error) Is(target error) bool { return target == ErrInvalid }

func Errorf(format string, args ...any) error {
	return &Error{msg: fmt.Sprintf(format, args...)}
}

func Text(
	name, value string,
	limit int,
) error {
	if strings.TrimSpace(value) == "" {
		return Errorf("%s is required", name)
	}
	return OptionalText(name, value, limit)
}

func OptionalText(
	name, value string,
	limit int,
) error {
	if n := utf8.RuneCountInString(value); n > limit {
		return Errorf("%s is %d characters; the limit is %d", name, n, limit)
	}
	return nil
}

// List checks the number of items and each item's length. item is the
// singular noun used in messages, such as "option".
func List(
	item string,
	items []string,
	minItems, maxItems, itemLimit int,
) error {
	if len(items) > maxItems {
		return Errorf("%s; the limit is %d", count(len(items), item), maxItems)
	}
	if len(items) < minItems {
		return Errorf("%s; at least %d are required", count(len(items), item), minItems)
	}
	for i, v := range items {
		if err := Text(fmt.Sprintf("%s %d", item, i+1), v, itemLimit); err != nil {
			return err
		}
	}
	return nil
}

func count(n int, item string) string {
	if n == 1 {
		return "1 " + item
	}
	return fmt.Sprintf("%d %ss", n, item)
}
