//go:build acceptbaseline

package main

import (
	"net/http"

	"github.com/yosukeno/pogo/webservice"
)

// hostCall: the Manager of the commit this is built from builds nothing.
func (h *qaHost) hostCall(w http.ResponseWriter, r *http.Request, _ webservice.Scope, _ string, _ []byte) {
	http.NotFound(w, r)
}
