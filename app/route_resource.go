package app

import (
	"fmt"
	"slices"
	"strings"
)

// Resource is the handlers of one resource's routes. Leave a field nil and
// its route is not registered.
//
// For r.Resource("posts", res) the routes, and their names, are:
//
//	Index    GET    /posts             posts.index
//	Create   GET    /posts/create      posts.create
//	Store    POST   /posts             posts.store
//	Show     GET    /posts/{id}        posts.show
//	Edit     GET    /posts/{id}/edit   posts.edit
//	Update   PUT    /posts/{id}        posts.update   (and PATCH, unnamed)
//	Destroy  DELETE /posts/{id}        posts.destroy
type Resource struct {
	Index   Handler
	Create  Handler
	Store   Handler
	Show    Handler
	Edit    Handler
	Update  Handler
	Destroy Handler
}

// ResourceRoutes is the routes a resource registered, or a subset of them
// (Reads, Writes). Configuring it configures each of its routes.
type ResourceRoutes struct {
	root    *ResourceRoutes
	router  *HTTPRouter
	param   string
	routes  []*Route
	actions []string
}

// Resource registers the routes of res under /name, named name.index …
// name.destroy. See Resource for the table.
//
//	r.Resource("posts", post.Resource()).Writes().UseBefore(auth.Protected)
func (r *HTTPRouter) Resource(name string, res Resource) *ResourceRoutes {
	return r.Group("").Resource(name, res)
}

// APIResource is Resource without Create and Edit, the two routes that serve
// an HTML form: an API client has no use for them.
func (r *HTTPRouter) APIResource(name string, res Resource) *ResourceRoutes {
	return r.Group("").APIResource(name, res)
}

// Resource registers the routes of res under this group's prefix and /name,
// named after the group's name prefix. See HTTPRouter.Resource.
func (g *Group) Resource(name string, res Resource) *ResourceRoutes {
	return g.resource(name, res)
}

// APIResource is Resource without Create and Edit.
func (g *Group) APIResource(name string, res Resource) *ResourceRoutes {
	res.Create, res.Edit = nil, nil
	return g.resource(name, res)
}

func (g *Group) resource(name string, res Resource) *ResourceRoutes {
	rr := &ResourceRoutes{router: g.router, param: "id"}
	if name == "" || strings.ContainsAny(name, "{}/") {
		g.router.problems = append(g.router.problems, fmt.Errorf("resource %q: the name must be a non-empty path segment without braces or slashes", name))
		return rr
	}
	base := "/" + name
	item := base + "/{id}"
	add := func(action, method, path string, h Handler, named bool) {
		if h == nil {
			return
		}
		route := g.addRoute(method, path, h)
		if named {
			route.Name(name + "." + action)
		}
		rr.routes = append(rr.routes, route)
		rr.actions = append(rr.actions, action)
	}
	add("index", "GET", base, res.Index, true)
	add("create", "GET", base+"/create", res.Create, true)
	add("store", "POST", base, res.Store, true)
	add("show", "GET", item, res.Show, true)
	add("edit", "GET", item+"/edit", res.Edit, true)
	add("update", "PUT", item, res.Update, true)
	add("update", "PATCH", item, res.Update, false)
	add("destroy", "DELETE", item, res.Destroy, true)
	return rr
}

// Reads is the resource's routes that only read: index, create, show and
// edit.
func (rr *ResourceRoutes) Reads() *ResourceRoutes {
	return rr.subset(func(action string) bool {
		return action == "index" || action == "create" || action == "show" || action == "edit"
	})
}

// Writes is the resource's routes that change something: store, update and
// destroy — POST, PUT, PATCH and DELETE.
func (rr *ResourceRoutes) Writes() *ResourceRoutes {
	return rr.subset(func(action string) bool {
		return action == "store" || action == "update" || action == "destroy"
	})
}

func (rr *ResourceRoutes) subset(keep func(string) bool) *ResourceRoutes {
	sub := &ResourceRoutes{root: rr.rootOf(), router: rr.router, param: rr.param}
	for i, action := range rr.actions {
		if keep(action) {
			sub.routes = append(sub.routes, rr.routes[i])
			sub.actions = append(sub.actions, action)
		}
	}
	return sub
}

func (rr *ResourceRoutes) rootOf() *ResourceRoutes {
	if rr.root != nil {
		return rr.root
	}
	return rr
}

// UseBefore adds middleware to each of these routes.
func (rr *ResourceRoutes) UseBefore(handlers ...Handler) *ResourceRoutes {
	for _, route := range rr.routes {
		route.UseBefore(handlers...)
	}
	return rr
}

// UseAfter adds handlers that run after each of these routes'.
func (rr *ResourceRoutes) UseAfter(handlers ...Handler) *ResourceRoutes {
	for _, route := range rr.routes {
		route.UseAfter(handlers...)
	}
	return rr
}

// Param renames the resource's placeholder from {id}, for every one of its
// routes, whichever subset it is called on:
//
//	r.Resource("posts", res).Param("post") // /posts/{post}, c.Param("post")
func (rr *ResourceRoutes) Param(name string) *ResourceRoutes {
	root := rr.rootOf()
	rr.router.mustBeOpen("rename a resource's placeholder")
	if !validParamName(name) {
		rr.router.problems = append(rr.router.problems, fmt.Errorf("resource placeholder %q is not a Go identifier", name))
		return rr
	}
	old, next := "{"+root.param+"}", "{"+name+"}"
	for _, route := range root.routes {
		route.Path = strings.Replace(route.Path, old, next, 1)
		for i := range route.constraints {
			if route.constraints[i].param == root.param {
				route.constraints[i].param = name
			}
		}
	}
	root.param = name
	rr.param = name
	return rr
}

// Where constrains the resource's placeholder on each of these routes that
// has it:
//
//	r.Resource("posts", res).Where(app.Digits)
func (rr *ResourceRoutes) Where(check Constraint) *ResourceRoutes {
	param := rr.rootOf().param
	for _, route := range rr.routes {
		if strings.Contains(route.Path, "{"+param+"}") {
			route.Where(param, check)
		}
	}
	return rr
}

// Route returns the named route registered for action — "index", "show",
// "update" (the PUT) … — or nil when its handler was nil.
func (rr *ResourceRoutes) Route(action string) *Route {
	i := slices.Index(rr.actions, action)
	if i < 0 {
		return nil
	}
	return rr.routes[i]
}
