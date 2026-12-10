package openapi

import (
	"fmt"
	"maps"
	"net/mail"
	"net/url"
	"slices"
)

// infoDocs checks info's documentation: a summary, description and terms
// of service, a contact and a license.
func (c *checker) infoDocs(info map[string]any) {
	c.text("#/info/summary", info["summary"])
	c.text("#/info/description", info["description"])
	c.link("#/info/termsOfService", info["termsOfService"])
	if contact, ok := info["contact"]; ok {
		c.contact("#/info/contact", contact)
	}
	if license, ok := info["license"]; ok {
		c.license("#/info/license", license)
	}
}

func (c *checker) contact(at string, v any) {
	m := c.object(at, v)
	c.allowKeys(at, m, "name", "url", "email")
	c.text(at+"/name", m["name"])
	c.link(at+"/url", m["url"])
	if email := c.text(at+"/email", m["email"]); email != "" {
		if address, err := mail.ParseAddress(email); err != nil || address.Address != email {
			c.fail(at+"/email", "is an email address, such as team@example.com")
		}
	}
}

// link checks a URL documentation gives, where one is given: an absolute
// http or https URL, which a reader of the documentation may follow.
func (c *checker) link(at string, v any) string {
	text := c.text(at, v)
	if text == "" {
		return ""
	}
	u, err := url.Parse(text)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		c.fail(at, "is an absolute http or https URL")
	}
	return text
}

func (c *checker) license(at string, v any) {
	m := c.object(at, v)
	c.allowKeys(at, m, "name", "identifier", "url")
	if c.text(at+"/name", m["name"]) == "" {
		c.fail(at, "a license needs a name")
	}
	identifier, link := c.text(at+"/identifier", m["identifier"]), c.link(at+"/url", m["url"])
	if identifier != "" && link != "" {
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
	if c.link(at+"/url", m["url"]) == "" {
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
			continue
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
