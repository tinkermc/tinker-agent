package auth

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strings"

	"connectrpc.com/connect/v2"
)

// Middleware reads "Authorization: Bearer <token>" and attaches the matching
// principal (master key or session user) to the request context. Missing or
// invalid credentials are left unauthenticated for the Connect interceptor to
// reject, except for public procedures such as Login.
func Middleware(store *Store, masterToken string, next http.Handler) http.Handler {
	master := []byte(masterToken)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var principal *Principal
		if masterToken == "" {
			// Legacy behaviour for local runs with no TINKER_TOKEN configured.
			principal = MasterPrincipal()
		} else {
			raw := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
			if raw != "" {
				if subtle.ConstantTimeCompare([]byte(raw), master) == 1 {
					principal = MasterPrincipal()
				} else if p, err := store.AuthenticateSession(raw); err == nil {
					principal = p
				}
			}
		}
		if principal != nil {
			r = r.WithContext(WithPrincipal(r.Context(), principal))
		}
		next.ServeHTTP(w, r)
	})
}

// Interceptor enforces authentication and per-RPC permissions. It is the
// security boundary: frontend gates are only a convenience.
func Interceptor() connect.ServerInterceptor {
	return func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			procedure := spec.Procedure
			if PublicProcedures[procedure] {
				return next(ctx, spec, stream)
			}

			principal, ok := PrincipalFromContext(ctx)
			if !ok {
				return connect.NewError(connect.CodeUnauthenticated, "wrong or missing token")
			}

			if principal.MustChangePassword() && !passwordChangeAllowedProcedure(procedure) {
				return connect.NewError(connect.CodeFailedPrecondition, "you must change your password before doing that")
			}

			required, known := RequiredPermission(procedure)
			if !known {
				return connect.NewError(connect.CodePermissionDenied, "this action is not allowed")
			}
			if required != "" && !principal.Can(required) {
				return connect.NewError(connect.CodePermissionDenied, "missing permission: "+required)
			}
			return next(ctx, spec, stream)
		}
	}
}
