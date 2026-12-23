package tools

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strowk/foxy-contexts/pkg/mcp"
	"github.com/strowk/mcp-k8s-go/internal/config"
	mock_k8s "github.com/strowk/mcp-k8s-go/internal/k8s/mock"
	"go.uber.org/mock/gomock"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/cache"
)

type fakeGenericInformer struct {
	informer cache.SharedIndexInformer
}

func (f *fakeGenericInformer) Informer() cache.SharedIndexInformer { return f.informer }

func (f *fakeGenericInformer) Lister() cache.GenericLister {
	return cache.NewGenericLister(f.informer.GetIndexer(), schema.GroupResource{Resource: "secrets"})
}

func newSecretInformer(t *testing.T) *fakeGenericInformer {
	t.Helper()
	informer := cache.NewSharedIndexInformer(&cache.ListWatch{}, &unstructured.Unstructured{}, 0, cache.Indexers{})
	secret := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "Secret",
		"metadata": map[string]any{
			"name":      "s1",
			"namespace": "default",
			"annotations": map[string]any{
				"kubectl.kubernetes.io/last-applied-configuration": `{"stringData":{"password":"secret"}}`,
			},
		},
		"data": map[string]any{"password": "c2VjcmV0"},
	}}
	require.NoError(t, informer.GetIndexer().Add(secret))
	return &fakeGenericInformer{informer: informer}
}

func TestGetResourceMasksSecretsRegardlessOfSpelling(t *testing.T) {
	previous := config.GlobalOptions.MaskSecrets
	config.GlobalOptions.MaskSecrets = true
	t.Cleanup(func() { config.GlobalOptions.MaskSecrets = previous })

	for _, tc := range []struct {
		name    string
		kind    string
		version string
	}{
		{name: "lower case version", kind: "Secret", version: "v1"},
		{name: "no version", kind: "Secret", version: ""},
		{name: "upper case version", kind: "Secret", version: "V1"},
		{name: "upper case kind", kind: "SECRET", version: "V1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			poolMock := mock_k8s.NewMockClientPool(ctrl)
			poolMock.EXPECT().GetInformer("ctx", tc.kind, "", tc.version).Return(newSecretInformer(t), nil)

			tool := NewGetResourceTool(poolMock)
			resp := tool.Callback(context.Background(), map[string]any{
				"context":   "ctx",
				"namespace": "default",
				"kind":      tc.kind,
				"version":   tc.version,
				"name":      "s1",
			})

			require.NotNil(t, resp.IsError)
			require.False(t, *resp.IsError)
			require.Len(t, resp.Content, 1)
			text := resp.Content[0].(mcp.TextContent).Text
			assert.Contains(t, text, `"password":"MASKED"`)
			assert.NotContains(t, text, "c2VjcmV0")
			assert.NotContains(t, text, "last-applied-configuration")
		})
	}
}

// renderConfigMap returns the get-k8s-resource output for a ConfigMap rendered with goTemplate.
func renderConfigMap(t *testing.T, data map[string]any, goTemplate string) string {
	t.Helper()
	informer := cache.NewSharedIndexInformer(&cache.ListWatch{}, &unstructured.Unstructured{}, 0, cache.Indexers{})
	require.NoError(t, informer.GetIndexer().Add(&unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata":   map[string]any{"name": "c1", "namespace": "default"},
		"data":       data,
	}}))

	ctrl := gomock.NewController(t)
	poolMock := mock_k8s.NewMockClientPool(ctrl)
	poolMock.EXPECT().GetInformer("ctx", "ConfigMap", "", "").Return(&fakeGenericInformer{informer: informer}, nil)

	resp := NewGetResourceTool(poolMock).Callback(context.Background(), map[string]any{
		"context":     "ctx",
		"namespace":   "default",
		"kind":        "ConfigMap",
		"name":        "c1",
		"go_template": goTemplate,
	})

	require.NotNil(t, resp.IsError)
	require.False(t, *resp.IsError)
	require.Len(t, resp.Content, 1)
	return resp.Content[0].(mcp.TextContent).Text
}

func TestGetResourceGoTemplateOutputIsNotHTMLEscaped(t *testing.T) {
	const run = `a && b > "out" <x> 'y' +1`
	assert.Equal(t, run, renderConfigMap(t, map[string]any{"run": run}, "{{.data.run}}"))
}

func TestGetResourceGoTemplateMissingValue(t *testing.T) {
	data := map[string]any{"run": "x"}
	// same as the default of kubectl -o go-template
	assert.Equal(t, "[<no value>]", renderConfigMap(t, data, "[{{.data.missing}}]"))
	assert.Equal(t, "[]", renderConfigMap(t, data, "[{{with .data.missing}}{{.}}{{end}}]"))
}
