package ettp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/msg"
)

const (
	GET     = "GET"
	POST    = "POST"
	PUT     = "PUT"
	PATCH   = "PATCH"
	DELETE  = "DELETE"
	HEAD    = "HEAD"
	OPTIONS = "OPTIONS"
	RPC     = "RPC"
)

var paramRegex = regexp.MustCompile(`^\{.*\}$`)

// Wildcard: the last segment of a route that takes the rest of the path (GET:/plugins/{scope}/*); its value is the
// path param "*", replaced in the resolve as "*" too (http://origin/*)
const Wildcard = "*"

var methods = map[string]bool{
	GET:     true,
	POST:    true,
	PUT:     true,
	PATCH:   true,
	DELETE:  true,
	HEAD:    true,
	OPTIONS: true,
	RPC:     true,
}

/**
* Router: Node of the route tree of one method: one segment per level (Param when it is {name}, Wildcard when it is
* the * that ends a route), with the Solver at the leaf. A segment resolves first by its name, then by the param and
* last by the wildcard, without backtracking.
**/
type Router struct {
	Tag    string             `json:"tag"`
	Param  string             `json:"param"`
	Solver *Solver            `json:"solver"`
	Router map[string]*Router `json:"router"`
	owner  *Router            `json:"-"`
}

/**
* newRouter
* @param tag string
* @return *Router
**/
func newRouter(tag string) *Router {
	return &Router{
		Tag:    tag,
		Router: make(map[string]*Router),
	}
}

/**
* ToJson
* @return et.Json
**/
func (s *Router) ToJson() et.Json {
	bt, err := json.Marshal(s)
	if err != nil {
		return et.Json{}
	}

	var result et.Json
	err = json.Unmarshal(bt, &result)
	if err != nil {
		return et.Json{}
	}

	return result
}

/**
* add
* @param tag string
* @return *Router
**/
func (s *Router) add(tag string) *Router {
	router := newRouter(tag)
	router.owner = s
	s.Router[router.Tag] = router
	return router
}

/**
* set
* @param kind TypeRouter, method, path, solver string, typeHeader TpHeader, header map[string]string, excludeHeader []string, version int
* @return *Solver, error
**/
func (s *Router) set(kind TypeRouter, method, path, solver string, typeHeader TpHeader, header map[string]string, excludeHeader []string, version int) (*Solver, error) {
	tags := strings.Split(path, "/")
	if len(tags) == 0 {
		return nil, fmt.Errorf(msg.MSG_PATH_INVALID, path)
	}

	isParam := func(tag string) bool {
		return paramRegex.MatchString(tag)
	}

	target := s
	for i, tag := range tags {
		if tag == "" {
			continue
		}

		if tag == Wildcard && i != len(tags)-1 {
			return nil, fmt.Errorf(msg.MSG_PATH_INVALID, path)
		}

		router, ok := target.Router[tag]
		if !ok {
			if isParam(tag) {
				target.Param = tag
			}
			router = target.add(tag)
		}

		target = router
		if i == len(tags)-1 {
			// The destinations of the tenants are announced apart (SetTenantRouter): the default one does not drop them
			var tenants map[string]string
			if target.Solver != nil {
				tenants = target.Solver.Tenants
			}
			target.Solver = newSolver(method, path)
			target.Solver.Tenants = tenants
			target.Solver.Kind = kind
			target.Solver.Solver = solver
			target.Solver.TypeHeader = typeHeader
			target.Solver.Header = header
			target.Solver.ExcludeHeader = excludeHeader
			target.Solver.Version = version
		}
	}

	if target.Solver == nil {
		return nil, fmt.Errorf(msg.MSG_SOLVER_NOT_BUILD, path)
	}

	return target.Solver, nil
}

/**
* find
* @param path string
* @return *Router, map[string]string, error
**/
func (s *Router) find(path string) (*Router, map[string]string, error) {
	tags := strings.Split(path, "/")
	if len(tags) == 0 {
		return nil, nil, fmt.Errorf(msg.MSG_PATH_INVALID, path)
	}

	params := make(map[string]string)
	result := s
	for i, tag := range tags {
		if len(tag) == 0 {
			continue
		}

		router, ok := result.Router[tag]
		if ok {
			result = router
			continue
		}

		querys := strings.Split(tag, "?")
		if len(querys) > 1 {
			query := querys[0]
			router, ok := result.Router[query]
			if ok {
				result = router
			}

			if result.Solver == nil {
				return nil, nil, fmt.Errorf(msg.MSG_SOLVER_NOT_FOUND, path)
			}

			if result.Solver.Method != GET {
				return nil, nil, fmt.Errorf(msg.MSG_SOLVER_NOT_FOUND, path)
			}

			break
		}

		matrix := strings.Split(tag, ";")
		if len(matrix) > 1 {
			segment := matrix[0]
			router, ok := result.Router[segment]
			if ok {
				result = router
			}

			if result.Solver == nil {
				return nil, nil, fmt.Errorf(msg.MSG_SOLVER_NOT_FOUND, path)
			}

			if result.Solver.Method != GET {
				return nil, nil, fmt.Errorf(msg.MSG_SOLVER_NOT_FOUND, path)
			}

			break
		}

		if result.Param != "" {
			paramKey := result.Param
			router, ok := result.Router[paramKey]
			if ok {
				result = router
				params[paramKey] = tag
				continue
			}
		}

		// A wildcard takes the rest of the path (it is the last resort of its node: there is no backtracking)
		router, ok = result.Router[Wildcard]
		if ok {
			params[Wildcard] = strings.Join(tags[i:], "/")
			result = router
			break
		}

		return nil, nil, fmt.Errorf(msg.MSG_SOLVER_NOT_FOUND, path)
	}

	// The prefix itself (/plugins/x/1.0 or /): the wildcard with an empty rest
	if result.Solver == nil {
		if router, ok := result.Router[Wildcard]; ok {
			params[Wildcard] = ""
			result = router
		}
	}

	if result.Solver == nil {
		return nil, nil, fmt.Errorf(msg.MSG_SOLVER_NOT_FOUND, path)
	}

	return result, params, nil
}

/**
* findResolver: The resolver of the request; tenant is the one of its token (empty without one), whose own destination
* the route uses if it has it
* @param r *http.Request, tenant string
* @return *Resolver, error
**/
func (s *Router) findResolver(req *http.Request, tenant string) (*Resolver, error) {
	// The escaped path: a parameter may carry an encoded "/" (%2F, like the id of an endpoint of the catalog), which
	// the decoded URL.Path would split into two segments. The params keep their encoding, so the proxied URL does too
	path := req.URL.EscapedPath()
	target, params, err := s.find(path)
	if err != nil {
		return nil, err
	}

	return newResolver(req, target.Solver, params, tenant)
}

/**
* delete: Quits the solver of the path and prunes the nodes left without a solver or children; a node that still
* solves another route (/a when /a/b is deleted) or has children (/a/b when /a is deleted) stays
* @param path string
* @return bool, error
**/
func (s *Router) delete(path string) (bool, error) {
	target, _, err := s.find(path)
	if err != nil {
		return false, err
	}

	target.Solver = nil
	for target.owner != nil && target.Solver == nil && len(target.Router) == 0 {
		owner := target.owner
		delete(owner.Router, target.Tag)
		if owner.Param == target.Tag {
			owner.Param = ""
		}
		target = owner
	}

	return true, nil
}
