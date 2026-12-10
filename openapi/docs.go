package openapi

import (
	"fmt"
	"maps"
	"slices"
)

// infoDocs checks info's documentation: a summary, description and terms
// of service, a contact and a license.
func (c *checker) infoDocs(info map[string]any) {
	for _, key := range []string{"summary", "description", "termsOfService"} {
		c.text("#/info/"+key, info[key])
	}
	if contact, ok := info["contact"]; ok {
		at := "#/info/contact"
		m := c.object(at, contact)
		c.allowKeys(at, m, "name", "url", "email")
		for _, key := range []string{"name", "url", "email"} {
			c.text(at+"/"+key, m[key])
		}
	}
	if license, ok := info["license"]; ok {
		c.license(c.object("#/info/license", license))
	}
}

func (c *checker) license(m map[string]any) {
	at := "#/info/license"
	c.allowKeys(at, m, "name", "identifier", "url")
	if c.text(at+"/name", m["name"]) == "" {
		c.fail(at, "a license needs a name")
	}
	identifier, url := c.text(at+"/identifier", m["identifier"]), c.text(at+"/url", m["url"])
	if identifier != "" && url != "" {
		c.fail(at, "a license takes an identifier or a url, not both")
	}
}

// externalDocs checks a link to documentation elsewhere, where one is given.
func (c *checker) externalDocs(at string, v any) {
	if v == nil {
		return
	}
	m := c.object(at, v)
	c.allowKeys(at, m, "url", "description")
	c.text(at+"/description", m["description"])
	if c.text(at+"/url", m["url"]) == "" {
		c.fail(at, "externalDocs needs a url")
	}
}

// tags checks the document's tags, each named once, and returns their
// names.
func (c *checker) tags(v any) map[string]bool {
	listed := map[string]bool{}
	items := c.list("#/tags", v)
	if !c.spendItems("#/tags", len(items)) {
		return listed
	}
	for i, item := range items {
		at := fmt.Sprintf("#/tags/%d", i)
		m := c.object(at, item)
		c.allowKeys(at, m, "name", "description", "externalDocs")
		c.text(at+"/description", m["description"])
		c.externalDocs(at+"/externalDocs", m["externalDocs"])
		name := c.text(at+"/name", m["name"])
		switch {
		case name == "":
			c.fail(at, "a tag needs a name")
		case listed[name]:
			c.fail(at+"/name", "tag %s is listed twice", shown(name))
		}
		listed[name] = true
	}
	return listed
}

// keepUsedTags refuses a tag no operation names, as an unused model is.
func (c *checker) keepUsedTags(listed map[string]bool) {
	for _, name := range slices.Sorted(maps.Keys(listed)) {
		if !c.usedTags[name] {
			c.fail("#/tags", "tag %s: no operation uses it; use it or remove it", shown(name))
		}
	}
}
