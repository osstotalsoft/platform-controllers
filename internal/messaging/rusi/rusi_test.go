package rusi

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewMetadata(t *testing.T) {
	t.Run("carries a message id, a correlation id and the source", func(t *testing.T) {
		metadata := newMetadata()

		assert.Len(t, metadata, 3)
		assert.Equal(t, "platform-controllers", metadata["nbb-source"])
		for _, header := range []string{"nbb-messageId", "nbb-correlationId"} {
			id, err := uuid.Parse(metadata[header])
			require.NoError(t, err, "%s is not a UUID: %q", header, metadata[header])
			assert.NotEqual(t, uuid.Nil, id, header)
		}
	})

	t.Run("the message id is not the correlation id", func(t *testing.T) {
		metadata := newMetadata()

		assert.NotEqual(t, metadata[CorrelationIdHeader], metadata[MessageIdHeader])
	})

	t.Run("every message gets its own message id and correlation id", func(t *testing.T) {
		messageIds, correlationIds := map[string]bool{}, map[string]bool{}
		for i := 0; i < 100; i++ {
			metadata := newMetadata()
			messageIds[metadata[MessageIdHeader]] = true
			correlationIds[metadata[CorrelationIdHeader]] = true
		}

		assert.Len(t, messageIds, 100)
		assert.Len(t, correlationIds, 100)
	})
}
