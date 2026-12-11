package httpapi

import (
	"net/http"
	"strings"
	"testing"
)

func TestThePageCanLogANote(t *testing.T) {
	h := newHarness(t, Config{Dev: true})
	decodeResponse(t, h.do(http.MethodPost, "/v1/page-notes", h.token, `{"note":"needs you with no card","task_id":"task_1","fields":{"requests":"rqst_1","hidden_as_sent":"rqst_1"}}`), http.StatusOK, nil)
	decodeResponse(t, h.do(http.MethodPost, "/v1/page-notes", h.token, `{"note":""}`), http.StatusBadRequest, nil)
	decodeResponse(t, h.do(http.MethodPost, "/v1/page-notes", h.token, `{"note":"x","fields":{"big":"`+strings.Repeat("a", pageNoteValueLimit+1)+`"}}`), http.StatusBadRequest, nil)
	decodeResponse(t, h.do(http.MethodPost, "/v1/page-notes", "", `{"note":"x"}`), http.StatusUnauthorized, nil)
}
