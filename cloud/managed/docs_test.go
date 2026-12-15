package managed

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The schema and the reader must agree. An editor that accepts a file that
// every tool refuses sends IT to a broken fleet. A file of the docs must pass
// both, because IT copies it.
func TestTheSchemaAndLoadAcceptTheExamplesOfTheDocs(t *testing.T) {
	docs, err := os.ReadFile("../../docs/cloud-managed.md")
	require.NoError(t, err)
	// git can check the docs out with CRLF line ends on Windows.
	text := strings.ReplaceAll(string(docs), "\r\n", "\n")
	blocks := regexp.MustCompile("(?s)```yaml\n(.*?)```").FindAllStringSubmatch(text, -1)
	examples := []string{fullFile}
	for _, b := range blocks {
		if strings.HasPrefix(b[1], "version: 1\n") {
			examples = append(examples, b[1])
		}
	}
	require.GreaterOrEqual(t, len(examples), 2, "the docs show a shared managed file")
	for i, ex := range examples {
		assert.NoError(t, validateSchema([]byte(ex)), "example %d", i)
		_, err := parse("cloud.yml", []byte(ex), scopeManaged, true)
		assert.NoError(t, err, "example %d", i)
	}
}
