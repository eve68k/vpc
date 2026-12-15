package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/eve68k/vpc/internal/agent"
	"github.com/eve68k/vpc/internal/vpc"
)

type VMs interface {
	Start(ctx context.Context, vm vpc.VMID) error
	Stop(ctx context.Context, vm vpc.VMID) error
}

func NewHandler(vms VMs) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /vms/{id}/start", func(w http.ResponseWriter, r *http.Request) {
		respond(w, vms.Start(r.Context(), vpc.VMID(r.PathValue("id"))))
	})
	mux.HandleFunc("POST /vms/{id}/stop", func(w http.ResponseWriter, r *http.Request) {
		respond(w, vms.Stop(r.Context(), vpc.VMID(r.PathValue("id"))))
	})
	return mux
}

func respond(w http.ResponseWriter, err error) {
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, agent.ErrNotPlaced):
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}
