package rusi

import (
	"context"
	"fmt"
	"os"

	"github.com/google/uuid"
	jsoniter "github.com/json-iterator/go"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	v1 "totalsoft.ro/platform-controllers/internal/messaging/rusi/v1"
)

var (
	conn *grpc.ClientConn
)

func newRusiClient(ctx context.Context) (cl v1.RusiClient, err error) {
	port := os.Getenv("RUSI_GRPC_PORT")
	address := fmt.Sprintf("localhost:%s", port)
	retryPolicy := `{
		"methodConfig": [{
		  "name": [{"service": "rusi.proto.runtime.v1.Rusi"}],
		  "waitForReady": true,
		  "retryPolicy": {
			  "MaxAttempts": 4,
			  "InitialBackoff": ".01s",
			  "MaxBackoff": ".01s",
			  "BackoffMultiplier": 1.0,
			  "RetryableStatusCodes": [ "UNAVAILABLE" ]
		  }
		  }]}`

	if conn == nil {
		ctx := context.TODO()
		conn, err = grpc.DialContext(ctx, address, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithDefaultServiceConfig(retryPolicy))
		if err != nil {
			return nil, err
		}
	}
	return v1.NewRusiClient(conn), nil
}

func marshal(data interface{}) ([]byte, error) {
	return jsoniter.Marshal(data)
}

// The metadata every published message carries, which rusi sends as the message's headers.
const (
	// MessageIdHeader identifies the message: a new id for each publish. A consumer recognises a redelivered message
	// by it.
	MessageIdHeader = "nbb-messageId"
	// CorrelationIdHeader correlates the message with what follows from it. Every publish starts a new correlation.
	CorrelationIdHeader = "nbb-correlationId"
	// SourceHeader names the publisher.
	SourceHeader = "nbb-source"

	source = "platform-controllers"
)

// newMetadata returns the metadata of one message: its own message id and correlation id, and the source.
func newMetadata() map[string]string {
	return map[string]string{
		MessageIdHeader:     uuid.New().String(),
		CorrelationIdHeader: uuid.New().String(),
		SourceHeader:        source,
	}
}

func Publish(ctx context.Context, topic string, data interface{}, platform string) error {
	var (
		rusiPubSubName string = fmt.Sprintf("%s-pubsub", platform)
	)
	rc, err := newRusiClient(ctx)
	if err != nil {
		return err
	}

	jsonData, err := marshal(data)
	if err != nil {
		return err
	}

	var pr = v1.PublishRequest{
		PubsubName: rusiPubSubName,
		Topic:      topic,
		Data:       jsonData,
		Metadata:   newMetadata(),
	}
	_, err = rc.Publish(ctx, &pr)
	return err
}
