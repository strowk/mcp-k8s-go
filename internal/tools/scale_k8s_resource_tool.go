package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/strowk/foxy-contexts/pkg/fxctx"
	"github.com/strowk/foxy-contexts/pkg/mcp"
	"github.com/strowk/foxy-contexts/pkg/toolinput"
	"github.com/strowk/mcp-k8s-go/internal/k8s"
	"github.com/strowk/mcp-k8s-go/internal/utils"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
)

// NewScaleK8sResourceTool creates a tool that sets the number of replicas
// of any resource implementing the scale subresource, similarly to kubectl scale.
func NewScaleK8sResourceTool(pool k8s.ClientPool) fxctx.Tool {
	contextProperty := "context"
	namespaceProperty := "namespace"
	kindProperty := "kind"
	groupProperty := "group"
	versionProperty := "version"
	nameProperty := "name"
	replicasProperty := "replicas"

	inputSchema := toolinput.NewToolInputSchema(
		toolinput.WithString(contextProperty, "Name of the Kubernetes context to use, defaults to current context"),
		toolinput.WithString(namespaceProperty, "Namespace of the resource to scale, defaults to namespace of the context"),
		toolinput.WithString(groupProperty, "API Group of the resource to scale"),
		toolinput.WithString(versionProperty, "API Version of the resource to scale"),
		toolinput.WithRequiredString(kindProperty, "Kind of resource to scale, for example deployment or statefulset"),
		toolinput.WithRequiredString(nameProperty, "Name of the resource to scale"),
		toolinput.WithRequiredNumber(replicasProperty, "Desired number of replicas"),
	)

	return fxctx.NewTool(
		&mcp.Tool{
			Name:        "scale-k8s-resource",
			Description: utils.Ptr("Set the number of replicas of any Kubernetes resource supporting scale subresource, like deployment or statefulset"),
			InputSchema: inputSchema.GetMcpToolInputSchema(),
		},
		func(ctx context.Context, args map[string]any) *mcp.CallToolResult {
			input, err := inputSchema.Validate(args)
			if err != nil {
				return utils.ErrResponse(err)
			}

			kind, err := input.String(kindProperty)
			if err != nil {
				return utils.ErrResponse(err)
			}

			name, err := input.String(nameProperty)
			if err != nil {
				return utils.ErrResponse(err)
			}

			replicasNumber, err := input.Number(replicasProperty)
			if err != nil {
				return utils.ErrResponse(err)
			}
			replicas, err := toReplicas(replicasNumber)
			if err != nil {
				return utils.ErrResponse(err)
			}

			k8sCtx := input.StringOr(contextProperty, "")
			if k8sCtx == "" {
				k8sCtx, err = k8s.GetCurrentContext()
				if err != nil {
					return utils.ErrResponse(err)
				}
			}

			group := input.StringOr(groupProperty, "")
			version := input.StringOr(versionProperty, "")
			namespace := input.StringOr(namespaceProperty, "")

			// resolving mapping goes through clientset, which also verifies that context is allowed
			mapping, err := pool.ResolveRESTMapping(k8sCtx, kind, group, version)
			if err != nil {
				return utils.ErrResponse(err)
			}

			dynamicClient, err := pool.GetDynamicClient(k8sCtx)
			if err != nil {
				return utils.ErrResponse(fmt.Errorf("failed to retrieve dynamic client from the client pool: %w", err))
			}

			var resourceClient dynamic.ResourceInterface
			if mapping.Scope.Name() == meta.RESTScopeNameNamespace {
				if namespace == "" {
					namespace, _, err = k8s.GetKubeConfigForContext(k8sCtx).Namespace()
					if err != nil {
						return utils.ErrResponse(fmt.Errorf("failed to determine namespace: %w", err))
					}
				}
				resourceClient = dynamicClient.Resource(mapping.Resource).Namespace(namespace)
			} else {
				resourceClient = dynamicClient.Resource(mapping.Resource)
			}

			patch, err := json.Marshal(map[string]any{
				"spec": map[string]any{
					"replicas": replicas,
				},
			})
			if err != nil {
				return utils.ErrResponse(fmt.Errorf("failed to create scale patch: %w", err))
			}

			_, err = resourceClient.Patch(ctx, name, types.MergePatchType, patch, metav1.PatchOptions{
				FieldManager: "mcp-k8s-go",
			}, "scale")
			if err != nil {
				return utils.ErrResponse(fmt.Errorf("failed to scale resource: %w", err))
			}

			gvk := mapping.GroupVersionKind
			resourceText := fmt.Sprintf("%s.%s/%s", strings.ToLower(mapping.Resource.Resource), gvk.Group, name)
			if gvk.Group == "" {
				resourceText = fmt.Sprintf("%s/%s", strings.ToLower(mapping.Resource.Resource), name)
			}

			return &mcp.CallToolResult{
				Meta: map[string]any{},
				Content: []any{
					mcp.TextContent{
						Type: "text",
						Text: fmt.Sprintf("%s scaled to %d replicas", resourceText, replicas),
					},
				},
				IsError: utils.Ptr(false),
			}
		},
	)
}

func toReplicas(value float64) (int32, error) {
	if value < 0 || value > math.MaxInt32 || value != math.Trunc(value) {
		return 0, fmt.Errorf("replicas must be a non-negative integer, got %v", value)
	}
	return int32(value), nil
}
