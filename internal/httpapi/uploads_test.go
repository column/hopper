package httpapi

import (
	"bytes"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/column/hopper/internal/workflow"
)

func TestAnImageUploadedOverHTTPIsSavedForTheSession(t *testing.T) {
	h := newHarness(t, Config{Dev: true})
	_, sess := h.task("x")
	png := "\x89PNG\r\n\x1a\n" + strings.Repeat("\x00", 32)

	var up workflow.Upload
	decodeResponse(t, h.do(http.MethodPost, "/v1/sessions/"+sess.ID+"/uploads", h.token, png), http.StatusOK, &up)
	if data, err := os.ReadFile(up.Path); err != nil || !bytes.Equal(data, []byte(png)) {
		t.Errorf("saved %q: %d bytes, %v", up.Path, len(data), err)
	}
	// Past the 64 KiB cap on other writes, up to the upload cap.
	big := png + strings.Repeat("\x00", 1<<20)
	decodeResponse(t, h.do(http.MethodPost, "/v1/sessions/"+sess.ID+"/uploads", h.token, big), http.StatusOK, &up)
	decodeResponse(t, h.do(http.MethodPost, "/v1/sessions/"+sess.ID+"/uploads", h.token, "hello"), http.StatusBadRequest, nil)
	decodeResponse(t, h.do(http.MethodPost, "/v1/sessions/s-nope/uploads", h.token, png), http.StatusNotFound, nil)
	decodeResponse(t, h.do(http.MethodPost, "/v1/sessions/"+sess.ID+"/uploads", "", png), http.StatusUnauthorized, nil)
}
