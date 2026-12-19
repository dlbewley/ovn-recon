package server

import "net/http"

// apiPrefix is where every REST route lives.
const apiPrefix = "/api/v1/"

// RESTGuard is the check in front of the REST routes (ovn-recon-49x):
// mcpauth.Authenticator.WrapREST, or mcpauth.RefuseREST when it cannot be set up.
type RESTGuard func(next http.Handler) http.Handler

// WithRESTGuard makes every /api/v1 route answer only a caller the guard lets
// through. The health routes stay open for the kubelet, and /mcp has a guard of
// its own (WithMCPGuard): its tools call the server in process, never over REST.
func (s *Server) WithRESTGuard(guard RESTGuard) *Server {
	s.restGuard = guard
	return s
}

func (s *Server) guardREST(next http.Handler) http.Handler {
	if s.restGuard == nil {
		return next
	}
	return s.restGuard(next)
}
