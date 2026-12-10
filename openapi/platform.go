package openapi

import (
	"embed"

	"go.yaml.in/yaml/v3"
)

// The platform's envelope models: an answer's data sits beside Meta, a
// page's items beside PageMeta, and a failure is an ErrorEnvelope.
const (
	MetaName          = "Meta"
	PageMetaName      = "PageMeta"
	ErrorEnvelopeName = "ErrorEnvelope"
)

// platformModels are the envelope's models, which only the envelope holds.
var platformModels = []string{MetaName, PageMetaName, ErrorEnvelopeName}

// PlatformFile is the platform's file of its envelope models, as an OpenAPI
// document's components, for an app's served document to hold unchanged.
const PlatformFile = "platform.yaml"

// PlatformFiles holds PlatformFile, for an app's API files to $ref.
//
//go:embed platform.yaml
var PlatformFiles embed.FS

// Platform is PlatformFile's content.
//
//go:embed platform.yaml
var Platform []byte

// platformSchemas are Platform's models, as JSON values.
var platformSchemas = func() map[string]any {
	var root yaml.Node
	if err := yaml.Unmarshal(Platform, &root); err != nil {
		panic(err)
	}
	doc, err := jsonValues(&root)
	if err != nil {
		panic(err)
	}
	components, _ := doc["components"].(map[string]any)
	schemas, _ := components["schemas"].(map[string]any)
	return schemas
}()
