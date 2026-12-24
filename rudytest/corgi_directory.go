package rudytest

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

func (c *Corgi) agentURL(project string) string {
	return c.base + "/v1/projects/" + project + "/agents/" + alias
}

func (c *Corgi) directoryEntry(project string) object {
	c.mu.Lock()
	defer c.mu.Unlock()
	status, url := "available", c.agentURL(project)
	if c.paused {
		status = "paused"
	}
	return object{"alias": alias, "kind": "managed", "status": status, "cardUrl": url + cardPath,
		"a2aHttpUrl": url + "/http", "a2aJsonRpcUrl": url + "/a2a", "mcpUrl": c.base + "/v1/projects/" + project + "/mcp",
		"businessContractSchema": c.contract, "resources": []any{}}
}

func (c *Corgi) listAgents(x *exchange) {
	if x.URL.Query().Get("cursor") != "" {
		c.fail(x, http.StatusBadRequest)
		return
	}
	body := marshal(object{"items": []object{c.directoryEntry(x.project)}})
	tag := fmt.Sprintf(`"%x"`, sha256.Sum256(body))
	x.w.Header().Set("ETag", tag)
	x.w.Header().Set("Cache-Control", "private, no-cache")
	x.w.Header().Set("Vary", "Authorization")
	for value := range strings.SplitSeq(strings.Join(x.Header.Values("If-None-Match"), ","), ",") {
		value = strings.TrimSpace(value)
		if value == "*" || strings.TrimPrefix(value, "W/") == tag {
			x.reply(http.StatusNotModified, "application/json", nil)
			return
		}
	}
	x.reply(http.StatusOK, "application/json", body)
}

func (c *Corgi) getAgent(x *exchange) {
	if x.target != alias {
		c.fail(x, http.StatusNotFound)
		return
	}
	x.reply(http.StatusOK, "application/json", marshal(c.directoryEntry(x.project)))
}

type child struct {
	Subproject
	key string
}

// findChild 須在持有 mu 時呼叫。
func (c *Corgi) findChild(id string) *child {
	i := slices.IndexFunc(c.children, func(p child) bool { return p.ProjectID == id })
	if i < 0 {
		return nil
	}
	return &c.children[i]
}

// childView 須在持有 mu 時呼叫。子專案沿用母專案的發布別名。
func (c *Corgi) childView(p child) object {
	status, available := "AVAILABLE", 1
	if c.paused {
		status, available = "UNAVAILABLE", 0
	}
	return object{"id": p.ProjectID, "parentProjectId": parentProject, "externalProjectId": p.ExternalProjectID, "name": p.Name,
		"revision": 1, "status": status, "configured": 1, "available": available, "total": 1,
		"permissions": object{"access": true, "createSubproject": false, "rename": false, "archive": false}}
}

func (c *Corgi) subproject(x *exchange) {
	status, body := http.StatusNotFound, object(nil)
	c.mu.Lock()
	switch x.op {
	case ListSubprojects:
		status, body = c.listChildren(x)
	case CreateSubproject:
		status, body = c.createChild(x)
	default:
		if p := c.findChild(x.target); p != nil {
			status, body = http.StatusOK, c.childView(*p)
			body["agents"] = []object{{"alias": alias, "enabled": true, "available": !c.paused}}
		}
	}
	c.mu.Unlock()
	if body == nil {
		c.fail(x, status)
		return
	}
	x.reply(status, "application/json", marshal(body))
}

var externalID = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

func (c *Corgi) listChildren(x *exchange) (int, object) {
	query := x.URL.Query()
	limit, start := 50, 0
	var limitErr, startErr error
	if query.Has("limit") {
		limit, limitErr = strconv.Atoi(query.Get("limit"))
	}
	if query.Has("cursor") {
		start, startErr = strconv.Atoi(query.Get("cursor"))
	}
	external, status := query.Get("externalProjectId"), query.Get("status")
	if limitErr != nil || startErr != nil || limit < 1 || limit > 100 || start < 0 || query.Has("externalProjectId") && !externalID.MatchString(external) {
		return http.StatusBadRequest, nil
	}
	items := []object{}
	for _, p := range c.children {
		view := c.childView(p)
		if (external == "" || p.ExternalProjectID == external) && (status == "" || view["status"] == status) {
			items = append(items, view)
		}
	}
	items = items[min(start, len(items)):]
	var next any
	if len(items) > limit {
		items, next = items[:limit], strconv.Itoa(start+limit)
	}
	return http.StatusOK, object{"subprojects": items, "nextCursor": next}
}

func (c *Corgi) createChild(x *exchange) (int, object) {
	var in struct {
		External string `json:"externalProjectId"`
		Name     string `json:"name"`
	}
	decoder := json.NewDecoder(bytes.NewReader(x.body))
	decoder.DisallowUnknownFields()
	keys := x.Header.Values("Idempotency-Key")
	if len(keys) != 1 || strings.TrimSpace(keys[0]) == "" || decoder.Decode(&in) != nil ||
		!externalID.MatchString(in.External) || strings.TrimSpace(in.Name) == "" || len(in.Name) > 256 {
		return http.StatusBadRequest, nil
	}
	for _, p := range c.children {
		switch same := p.ExternalProjectID == in.External && p.Name == in.Name; {
		case p.key == keys[0] && same:
			return http.StatusOK, c.childView(p)
		case p.key == keys[0], p.ExternalProjectID == in.External:
			return http.StatusConflict, nil
		}
	}
	p := child{Subproject{"project-" + strconv.Itoa(len(c.children)+2), in.External, in.Name}, keys[0]}
	c.children = append(c.children, p)
	return http.StatusCreated, c.childView(p)
}
