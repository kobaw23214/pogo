package webservice

import "context"

// PreviewGateway publishes a ready, isolated runtime at the signed-in viewer
// address for a workspace copy. These runtimes never receive a bearer website URL.
type PreviewGateway interface {
	PublishPreview(context.Context, string, Record) (string, error)
	UnpublishPreview(context.Context, string) error
}
