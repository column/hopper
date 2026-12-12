// Package ids makes hopper's record IDs: a four-letter kind, an underscore
// and a KSUID, such as task_2JxZ3b8Kq1rN0vYtW7mPpLcX4dE. A KSUID is a
// 4-byte timestamp and 16 random bytes in 27 base62 characters, so IDs of
// one kind sort by when they were made.
package ids

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"math/big"
	"time"
)

// The kinds of record, each four letters.
const (
	Task    = "task"
	Session = "sess"
	Request = "rqst"
	Run     = "runs"
	Parent  = "prnt"
	Doc     = "docu"
	Note    = "note"
	Comment = "cmnt"
	Message = "mesg"
	Reply   = "rply"
	Loop    = "loop"
	Grant   = "grnt"
	Todo    = "todo"
	Later   = "latr"
	Timer   = "timr"
	Deploy  = "dply"
	Check   = "chck"
)

// epoch is KSUID's: 2014-05-13T16:53:20Z, so its 32-bit seconds last into 2150.
const epoch = 1400000000

const (
	alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	// ksuidLen is 20 bytes in base62.
	ksuidLen = 27
)

// New returns a new ID of kind, which must be four letters.
func New(kind string) string {
	return NewAt(kind, time.Now())
}

// NewAt returns a new ID of kind with at as its timestamp.
func NewAt(kind string, at time.Time) string {
	if len(kind) != 4 {
		panic(fmt.Sprintf("ids: kind %q is not four letters", kind))
	}
	var b [20]byte
	binary.BigEndian.PutUint32(b[:4], uint32(at.Unix()-epoch))
	_, _ = rand.Read(b[4:])
	return kind + "_" + encode(b)
}

func encode(b [20]byte) string {
	n := new(big.Int).SetBytes(b[:])
	base := big.NewInt(int64(len(alphabet)))
	out := make([]byte, ksuidLen)
	mod := new(big.Int)
	for i := ksuidLen - 1; i >= 0; i-- {
		n.DivMod(n, base, mod)
		out[i] = alphabet[mod.Int64()]
	}
	return string(out)
}

// Kind returns the kind of an ID in this format, or "" for any other ID,
// such as one made before it (t-h10yve0m).
func Kind(id string) string {
	if len(id) != 4+1+ksuidLen || id[4] != '_' {
		return ""
	}
	return id[:4]
}
