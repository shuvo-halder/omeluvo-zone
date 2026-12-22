package httpapi

import (
	_ "embed"
	"net/http"
	"strings"
)

// installAgentScript is an embedded copy of scripts/install-agent.sh at the
// repo root (kept byte-identical by TestInstallScriptInSync). The panel URL
// placeholder is replaced with this deployment's public URL so the join
// command works without extra flags.
//
//go:embed install-agent.sh
var installAgentScript string

func (s *Server) handleInstallAgentScript(w http.ResponseWriter, r *http.Request) {
	script := strings.ReplaceAll(installAgentScript, "__OZ_PANEL_URL__", s.cfg.PanelPublicURL)
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write([]byte(script))
}
