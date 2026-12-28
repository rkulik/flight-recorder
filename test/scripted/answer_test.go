package scripted

import (
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestAnswersAreSentOnce(t *testing.T) {
	t.Parallel()
	server := newConnectedServer(t)

	result, err := server.connect().CallTool(t.Context(), &mcp.CallToolParams{Name: "get_system_state"})
	if err != nil {
		t.Fatal(err)
	}

	if len(result.Content) != 1 || result.StructuredContent != nil {
		t.Errorf("want the answer as text only, got %d texts and %v", len(result.Content), result.StructuredContent)
	}
}
