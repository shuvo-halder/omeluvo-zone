package httpapi

import (
	_ "embed"
	"net/http"
	"strings"
)

// installAgentScript is an embedded copy of scripts/install-agent.sh at the
// repo root (kept byte-identical by TestInstallScriptInSync). The panel URL
// placeholder (first occurrence only, the default value) is replaced with
// this deployment's public URL so the join command works without extra
// flags. The later placeholder comparison must stay literal, otherwise the
// served script rejects its own panel URL as "required".
//
//go:embed install-agent.sh
var installAgentScript string

func (s *Server) handleInstallAgentScript(w http.ResponseWriter, r *http.Request) {
	script := strings.Replace(installAgentScript, "__OZ_PANEL_URL__", s.cfg.PanelPublicURL, 1)
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write([]byte(script))
}
