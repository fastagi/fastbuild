package bootstrap

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/app"
	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/health"
	"github.com/fastagi/fastbuild/api/internal/infra/metrics"
	"github.com/fastagi/fastbuild/api/internal/infra/preflight"
	"github.com/fastagi/fastbuild/api/internal/infra/router"
	"github.com/fastagi/fastbuild/api/internal/starter"
	"github.com/fastagi/fastbuild/api/internal/starter/assembly"
	"github.com/fastagi/fastbuild/api/pkg/response"
	"github.com/fastagi/fastbuild/api/routes"
)

// AssembleHTTPRoutes is the one runtime registration seam shared by the HTTP server and operator
// discovery, so route inventory cannot silently omit operational endpoints. It
// assembles every core and starter-owned HTTP route onto engine and runs the
// assembly validation pass: one walk over the routes, named middleware, error mappings, permission
// keys, and starter-owned migrations and seeders, returning every problem it finds in deterministic
// order. It needs neither the network nor the database.
//
// A defective registration is left out of the engine, so the caller MUST NOT serve the engine when
// the returned list is not empty. `serve`, `doctor`, and `route:list` all go through this function,
// so they report the same list.
func AssembleHTTPRoutes(engine *gin.Engine, application *app.Application) (*health.Health, []preflight.Problem) {
	h, _, problems := AssembleHTTPRouter(engine, application)
	return h, problems
}

// AssembleHTTPRouter is AssembleHTTPRoutes that also returns the assembled router, which carries
// the authorization metadata routes declare, for route discovery.
func AssembleHTTPRouter(
	engine *gin.Engine,
	application *app.Application,
) (*health.Health, *router.Router, []preflight.Problem) {
	previousMode := gin.Mode()
	gin.SetMode(gin.ReleaseMode)
	defer gin.SetMode(previousMode)

	h := health.New()
	h.Register("database", health.DatabaseChecker(application.DB))
	h.RegisterRoutes(engine)
	if application.Config.Metrics.Enabled {
		engine.GET("/metrics", metrics.Handler())
	}
	assembled, problems := routes.Assemble(engine, application.Starters)

	modules := application.Starters.Modules()
	problems = append(problems, checkErrorMappings(errorMappingSources(modules), domain.ErrorCodes())...)
	problems = append(problems, starter.AssetProblems()...)
	// Module checks run last: they inspect what route registration asked of the module.
	for _, module := range modules {
		if checker, ok := module.(assembly.PreflightModule); ok {
			problems = append(problems, checker.Preflight()...)
		}
	}
	preflight.Sort(problems)
	return h, assembled, problems
}

// errorMappingSource is the error mappings one owner registers.
type errorMappingSource struct {
	owner         string
	registrations []response.ErrorRegistration
}

// errorMappingSources replays each owner's registrations on a scratch mapper, so the check can see
// who registered what without changing the mapper that serves requests.
func errorMappingSources(modules []assembly.Module) []errorMappingSource {
	core := &response.ErrorMapper{}
	registerCoreErrorMappings(core)
	sources := []errorMappingSource{{owner: preflight.OwnerCore, registrations: core.Registrations()}}
	for _, module := range modules {
		errorModule, ok := module.(assembly.ErrorModule)
		if !ok {
			continue
		}
		scratch := &response.ErrorMapper{}
		errorModule.RegisterErrorMappings(scratch)
		sources = append(sources, errorMappingSource{owner: module.Name(), registrations: scratch.Registrations()})
	}
	return sources
}

var errorCodePattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]*(\.[A-Z][A-Z0-9_]*)+$`)

// checkErrorMappings validates the public error contract the active starters assemble:
//
//   - a domain code is declared once (two constants sharing a value make clients unable to tell
//     the errors apart);
//   - a mapping uses a well-formed code and a 4xx/5xx status;
//   - a mapped code in a namespace the domain catalog owns (USER.*, AUTH.*, ...) is declared in
//     internal/domain/error_codes.go. A starter may own a new namespace with constants in its own
//     package, which is how plugins ship codes without editing core files;
//   - one error is not mapped to two different responses, where the last registration would win
//     silently.
func checkErrorMappings(mappings []errorMappingSource, domainCodes []string) []preflight.Problem {
	var problems []preflight.Problem

	declared := make(map[string]struct{}, len(domainCodes))
	namespaces := make(map[string]struct{})
	for _, code := range domainCodes {
		if _, duplicate := declared[code]; duplicate {
			problems = append(problems, preflight.Problem{
				Code:    preflight.CodeErrorCodeDuplicate,
				Owner:   preflight.OwnerCore,
				Message: fmt.Sprintf("error code %q is declared by more than one constant", code),
				Hint:    "give each error in internal/domain/error_codes.go its own code",
			})
			continue
		}
		declared[code] = struct{}{}
		namespaces[errorCodeNamespace(code)] = struct{}{}
	}
	// Transport codes mirror the shared COMMON.* domain codes on purpose, so they are known but do
	// not take part in the duplicate check.
	for _, code := range response.TransportErrorCodes() {
		declared[code] = struct{}{}
		namespaces[errorCodeNamespace(code)] = struct{}{}
	}

	type firstMapping struct {
		owner      string
		descriptor response.ErrorDescriptor
	}
	seen := make(map[error]firstMapping)
	for _, source := range mappings {
		for _, registration := range source.registrations {
			descriptor := registration.Descriptor
			subject := fmt.Sprintf("error %q", fmt.Sprint(registration.Err))

			if !errorCodePattern.MatchString(descriptor.ErrorCode) {
				problems = append(problems, preflight.Problem{
					Code:    preflight.CodeErrorCodeMalformed,
					Owner:   source.owner,
					Message: fmt.Sprintf("%s is mapped to malformed error code %q", subject, descriptor.ErrorCode),
					Hint:    "use UPPERCASE dotted segments, for example USER.NOT_FOUND",
				})
			} else if _, known := declared[descriptor.ErrorCode]; !known && !ownsNamespace(source.owner, descriptor.ErrorCode, namespaces) {
				problems = append(problems, preflight.Problem{
					Code:    preflight.CodeErrorCodeUnknown,
					Owner:   source.owner,
					Message: fmt.Sprintf("%s is mapped to undeclared error code %q", subject, descriptor.ErrorCode),
					Hint:    "declare the code in internal/domain/error_codes.go and domain.ErrorCodes(), or fix the code",
				})
			}
			if descriptor.StatusCode < http.StatusBadRequest || descriptor.StatusCode > 599 {
				problems = append(problems, preflight.Problem{
					Code:    preflight.CodeErrorStatusInvalid,
					Owner:   source.owner,
					Message: fmt.Sprintf("%s is mapped to HTTP status %d", subject, descriptor.StatusCode),
					Hint:    "an error mapping must use a 4xx or 5xx status",
				})
			}

			first, mapped := seen[registration.Err]
			if !mapped {
				seen[registration.Err] = firstMapping{owner: source.owner, descriptor: descriptor}
				continue
			}
			if first.descriptor != descriptor {
				problems = append(problems, preflight.Problem{
					Code:  preflight.CodeErrorMappingConflict,
					Owner: source.owner,
					Message: fmt.Sprintf(
						"%s is mapped to %d %s by %s and to %d %s by %s",
						subject,
						first.descriptor.StatusCode, first.descriptor.ErrorCode, first.owner,
						descriptor.StatusCode, descriptor.ErrorCode, source.owner,
					),
					Hint: "keep one mapping per error; the later registration would silently replace the earlier one",
				})
			}
		}
	}
	return problems
}

func errorCodeNamespace(code string) string {
	namespace, _, _ := strings.Cut(code, ".")
	return namespace
}

// ownsNamespace reports whether a starter may map an undeclared code: only in a namespace the
// domain catalog does not use. Core code always maps declared codes.
func ownsNamespace(owner, code string, domainNamespaces map[string]struct{}) bool {
	if owner == preflight.OwnerCore {
		return false
	}
	_, taken := domainNamespaces[errorCodeNamespace(code)]
	return !taken
}
