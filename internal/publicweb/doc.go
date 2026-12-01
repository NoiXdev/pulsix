// Package publicweb is what the manager's public, anonymous listeners
// share (status pages 5A-2 R1): the rollout links' (internal/rolloutweb,
// backlog 3.137b) and the status pages' (internal/statusweb). It holds the
// certificate reloader, the serve loop of a listener of its own, the
// strict response headers, the panic guard and the language pick. What
// each listener answers stays in its own package.
package publicweb
