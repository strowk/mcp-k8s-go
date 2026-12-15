package tools

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strowk/foxy-contexts/pkg/mcp"
	mock_k8s "github.com/strowk/mcp-k8s-go/internal/k8s/mock"
	"go.uber.org/mock/gomock"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"
)

var deploymentMapping = &meta.RESTMapping{
	Resource:         schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"},
	GroupVersionKind: schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "Deployment"},
	Scope:            meta.RESTScopeNamespace,
}

func TestScaleResourcePatchesScaleSubresource(t *testing.T) {
	ctrl := gomock.NewController(t)
	poolMock := mock_k8s.NewMockClientPool(ctrl)

	dynamicClient := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
	var patchAction k8stesting.PatchAction
	dynamicClient.PrependReactor("patch", "deployments", func(action k8stesting.Action) (bool, runtime.Object, error) {
		patchAction = action.(k8stesting.PatchAction)
		return true, &unstructured.Unstructured{Object: map[string]any{}}, nil
	})

	poolMock.EXPECT().ResolveRESTMapping("ctx", "deployment", "", "").Return(deploymentMapping, nil)
	poolMock.EXPECT().GetDynamicClient("ctx").Return(dynamicClient, nil)

	tool := NewScaleK8sResourceTool(poolMock)
	resp := tool.Callback(context.Background(), map[string]any{
		"context":   "ctx",
		"namespace": "test",
		"kind":      "deployment",
		"name":      "nginx",
		"replicas":  float64(3),
	})

	require.NotNil(t, resp.IsError)
	require.False(t, *resp.IsError, "unexpected error: %v", resp.Content)
	require.Len(t, resp.Content, 1)
	assert.Equal(t, "deployments.apps/nginx scaled to 3 replicas", resp.Content[0].(mcp.TextContent).Text)

	require.NotNil(t, patchAction)
	assert.Equal(t, "scale", patchAction.GetSubresource())
	assert.Equal(t, "test", patchAction.GetNamespace())
	assert.Equal(t, "nginx", patchAction.GetName())
	assert.Equal(t, types.MergePatchType, patchAction.GetPatchType())
	assert.JSONEq(t, `{"spec":{"replicas":3}}`, string(patchAction.GetPatch()))
}

func TestScaleResourceRejectsInvalidReplicas(t *testing.T) {
	for _, replicas := range []float64{-1, 1.5} {
		ctrl := gomock.NewController(t)
		poolMock := mock_k8s.NewMockClientPool(ctrl)

		tool := NewScaleK8sResourceTool(poolMock)
		resp := tool.Callback(context.Background(), map[string]any{
			"context":  "ctx",
			"kind":     "deployment",
			"name":     "nginx",
			"replicas": replicas,
		})

		require.NotNil(t, resp.IsError)
		assert.True(t, *resp.IsError)
		assert.Contains(t, resp.Content[0].(mcp.TextContent).Text, "replicas must be a non-negative integer")
	}
}

func TestScaleResourceReturnsResolveError(t *testing.T) {
	ctrl := gomock.NewController(t)
	poolMock := mock_k8s.NewMockClientPool(ctrl)
	poolMock.EXPECT().ResolveRESTMapping("ctx", "unknown", "", "").Return(nil, errors.New("resource //unknown not found"))

	tool := NewScaleK8sResourceTool(poolMock)
	resp := tool.Callback(context.Background(), map[string]any{
		"context":  "ctx",
		"kind":     "unknown",
		"name":     "nginx",
		"replicas": float64(1),
	})

	require.NotNil(t, resp.IsError)
	assert.True(t, *resp.IsError)
	assert.Equal(t, "resource //unknown not found", resp.Content[0].(mcp.TextContent).Text)
}
