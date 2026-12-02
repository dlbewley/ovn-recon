package server

import "net/http"

// MCPGuard is the direct-access mode's check in front of /mcp
// (ovn-recon-khy.6): mcpauth.Authenticator implements it.
type MCPGuard interface {
	// Wrap puts the bearer-token check in front of the MCP handler.
	Wrap(next http.Handler) http.Handler
	// MetadataPaths are where the protected resource metadata is served.
	MetadataPaths() []string
	// MetadataHandler serves that metadata.
	MetadataHandler() http.Handler
}

// WithMCPGuard turns on direct-access mode: /mcp answers only a caller the
// guard lets through, and the guard's metadata paths are served. It changes
// nothing unless WithMCP is also called, and never touches the REST or health
// routes. Without it /mcp is served as before, to whoever the NetworkPolicy
// admits (gateway-trusted mode).
func (s *Server) WithMCPGuard(guard MCPGuard) *Server {
	s.mcpGuard = guard
	return s
}

// mountMCP adds the MCP routes to mux.
func (s *Server) mountMCP(mux *http.ServeMux, path string, handler http.Handler) {
	if s.mcpGuard == nil {
		mux.Handle(path, handler)
		return
	}
	mux.Handle(path, s.mcpGuard.Wrap(handler))
	metadata := s.mcpGuard.MetadataHandler()
	for _, metadataPath := range s.mcpGuard.MetadataPaths() {
		mux.Handle(metadataPath, metadata)
	}
}
