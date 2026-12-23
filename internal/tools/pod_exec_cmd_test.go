package tools

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strowk/foxy-contexts/pkg/mcp"
	mock_k8s "github.com/strowk/mcp-k8s-go/internal/k8s/mock"
	"go.uber.org/mock/gomock"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/httpstream"
	"k8s.io/apimachinery/pkg/util/httpstream/spdy"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// newExecServer fakes the API server for one pod whose exec writes to both
// streams and then finishes with the given status.
func newExecServer(t *testing.T, status metav1.Status) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/api/v1/namespaces/default/pods/p1" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"Pod","spec":{"containers":[{"name":"c"}]}}`)
			return
		}
		if _, err := httpstream.Handshake(req, w, []string{"v4.channel.k8s.io"}); err != nil {
			return
		}
		streams := make(chan httpstream.Stream, 4)
		conn := spdy.NewResponseUpgrader().UpgradeResponse(w, req, func(s httpstream.Stream, _ <-chan struct{}) error {
			streams <- s
			return nil
		})
		if conn == nil {
			return
		}
		defer func() { _ = conn.Close() }()

		byType := map[string]httpstream.Stream{}
		for range 4 {
			s := <-streams
			byType[s.Headers().Get("streamType")] = s
		}
		_, _ = io.WriteString(byType["stdout"], "out")
		_, _ = io.WriteString(byType["stderr"], "err")
		_ = byType["stdout"].Close()
		_ = byType["stderr"].Close()
		_ = json.NewEncoder(byType["error"]).Encode(status)
		_ = byType["error"].Close()
		<-conn.CloseChan()
	}))
	t.Cleanup(server.Close)
	return server
}

// podExec runs k8s-pod-exec against the fake server.
func podExec(t *testing.T, status metav1.Status) *mcp.CallToolResult {
	t.Helper()
	server := newExecServer(t, status)

	kubeconfig := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(kubeconfig, []byte(`{"current-context":"ctx",`+
		`"clusters":[{"name":"c","cluster":{"server":"`+server.URL+`"}}],`+
		`"contexts":[{"name":"ctx","context":{"cluster":"c"}}]}`), 0o600))
	t.Setenv("KUBECONFIG", kubeconfig)

	clientset, err := kubernetes.NewForConfig(&rest.Config{Host: server.URL})
	require.NoError(t, err)
	poolMock := mock_k8s.NewMockClientPool(gomock.NewController(t))
	poolMock.EXPECT().GetClientset("ctx").Return(clientset, nil)

	return NewPodExecCommandTool(poolMock).Callback(context.Background(), map[string]any{
		"context":   "ctx",
		"namespace": "default",
		"pod":       "p1",
		"command":   "ls /nope",
	})
}

func exitStatus(code string) metav1.Status {
	return metav1.Status{
		Status:  metav1.StatusFailure,
		Reason:  "NonZeroExitCode",
		Details: &metav1.StatusDetails{Causes: []metav1.StatusCause{{Type: "ExitCode", Message: code}}},
	}
}

func texts(resp *mcp.CallToolResult) []string {
	var out []string
	for _, c := range resp.Content {
		out = append(out, c.(mcp.TextContent).Text)
	}
	return out
}

func TestPodExecKeepsOutputOnNonZeroExit(t *testing.T) {
	resp := podExec(t, exitStatus("2"))

	require.NotNil(t, resp.IsError)
	assert.True(t, *resp.IsError)
	assert.Equal(t, []string{
		"command execute failed: command terminated with exit code 2",
		`{"stdout":"out","stderr":"err"}`,
	}, texts(resp))
}

func TestPodExecSuccess(t *testing.T) {
	resp := podExec(t, metav1.Status{Status: metav1.StatusSuccess})

	require.NotNil(t, resp.IsError)
	assert.False(t, *resp.IsError)
	assert.Equal(t, []string{`{"stdout":"out","stderr":"err"}`}, texts(resp))
}

func TestPodExecFailureWithoutExitCode(t *testing.T) {
	resp := podExec(t, metav1.Status{Status: metav1.StatusFailure, Message: "container not found"})

	require.NotNil(t, resp.IsError)
	assert.True(t, *resp.IsError)
	assert.Equal(t, []string{"command execute failed: container not found"}, texts(resp))
}
