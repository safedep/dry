package async

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRedactNatsURL(t *testing.T) {
	cases := []struct {
		name   string
		url    string
		secret string
		want   string
	}{
		{name: "user and password", url: "nats://writer:s3cret@nats.internal:4222",
			secret: "s3cret", want: "nats://nats.internal:4222"},
		{name: "token", url: "nats://t0ken@nats.internal:4222",
			secret: "t0ken", want: "nats://nats.internal:4222"},
		{name: "no scheme", url: "writer:s3cret@nats.internal:4222",
			secret: "s3cret", want: "nats.internal:4222"},
		{name: "password on the second server only", url: "nats://a:4222, tls://writer:s3cret@b:4222/",
			secret: "s3cret", want: "nats://a:4222,tls://b:4222"},
		{name: "password with an at sign", url: "nats://writer:s3@cret@nats.internal:4222",
			secret: "cret", want: "nats://nats.internal:4222"},
		{name: "token with a slash", url: "nats://t0k/en@nats.internal:4222",
			secret: "t0k", want: "<redacted>"},
		{name: "value that does not parse", url: "nats://writer:s3cret%zz@nats.internal:4222",
			secret: "s3cret", want: "<redacted>"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := redactNatsURL(tc.url)
			assert.Equal(t, tc.want, got)
			assert.NotContains(t, got, tc.secret)
		})
	}
}
