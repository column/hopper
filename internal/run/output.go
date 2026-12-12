package run

import (
	"bytes"
	"fmt"
)

// outputCutPrefix heads a kept output file whose start was cut.
const outputCutPrefix = "[hopper] the first "

// OutputCutNote is the line that heads a kept output file whose first cut
// bytes are gone.
func OutputCutNote(cut int64) string {
	return fmt.Sprintf("%s%d bytes of this output are cut; the rest follows.\n", outputCutPrefix, cut)
}

// OutputCutNoteLimit bounds the note's length.
const OutputCutNoteLimit = 128

// OutputWasCut is whether a kept output file starts with OutputCutNote.
func OutputWasCut(data []byte) bool { return bytes.HasPrefix(data, []byte(outputCutPrefix)) }
