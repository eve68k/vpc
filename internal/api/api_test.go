package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eve68k/vpc/internal/agent"
	"github.com/eve68k/vpc/internal/vpc"
)

type call struct {
	op string
	vm vpc.VMID
}

type stubVMs struct {
	calls []call
	err   error
}

func (s *stubVMs) Start(_ context.Context, vm vpc.VMID) error {
	s.calls = append(s.calls, call{"start", vm})
	return s.err
}

func (s *stubVMs) Stop(_ context.Context, vm vpc.VMID) error {
	s.calls = append(s.calls, call{"stop", vm})
	return s.err
}

func serve(h http.Handler, method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func TestHandler_パスのVMIDでVMを起動停止し成功すると204を返す(t *testing.T) {
	for _, op := range []string{"start", "stop"} {
		t.Run(op, func(t *testing.T) {
			vms := &stubVMs{}

			rec := serve(NewHandler(vms), http.MethodPost, "/vms/vm_01h455vb4pex5vsknk084sn02q/"+op)

			if rec.Code != http.StatusNoContent {
				t.Errorf("status: got %d, want 204", rec.Code)
			}
			want := call{op, "vm_01h455vb4pex5vsknk084sn02q"}
			if len(vms.calls) != 1 || vms.calls[0] != want {
				t.Errorf("calls: got %v, want [%v]", vms.calls, want)
			}
		})
	}
}

func TestHandler_失敗の種類に応じたステータスを返す(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"自ホストに配置されていない", fmt.Errorf("wrap: %w", agent.ErrNotPlaced), http.StatusConflict},
		{"その他", errors.New("boom"), http.StatusInternalServerError},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := serve(NewHandler(&stubVMs{err: c.err}), http.MethodPost, "/vms/vm1/start")

			if rec.Code != c.want {
				t.Errorf("got %d, want %d", rec.Code, c.want)
			}
		})
	}
}

func TestHandler_POST以外は受け付けない(t *testing.T) {
	vms := &stubVMs{}

	rec := serve(NewHandler(vms), http.MethodGet, "/vms/vm1/start")

	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("status: got %d, want 405", rec.Code)
	}
	if len(vms.calls) != 0 {
		t.Errorf("calls: got %v, want none", vms.calls)
	}
}
