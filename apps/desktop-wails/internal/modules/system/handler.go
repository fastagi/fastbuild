// Package system reports what the running application is and where it keeps data.
package system

import (
	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/infra/config"
	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/infra/localserver"
)

// Info describes the running application.
type Info struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	DataDir string `json:"data_dir"`
	// ServerAddress is empty when the local server is not running.
	ServerAddress string `json:"server_address"`
}

// Handler exposes application information to the interface.
type Handler struct {
	cfg    config.Config
	server *localserver.Server
}

// NewHandler returns a handler for the running application.
func NewHandler(cfg config.Config, server *localserver.Server) *Handler {
	return &Handler{cfg: cfg, server: server}
}

// Info returns the current state.
func (h *Handler) Info() Info {
	return Info{
		Name: config.AppName, Version: config.Version,
		DataDir: h.cfg.DataDir, ServerAddress: h.server.Addr(),
	}
}
