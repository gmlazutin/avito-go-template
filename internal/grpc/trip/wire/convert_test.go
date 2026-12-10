package wire_test

import (
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	domain "github.com/gmlazutin/avito-go-template/internal/domain/trip"
	"github.com/gmlazutin/avito-go-template/internal/grpc/trip/wire"
)

func TestTimestampPresence(t *testing.T) {
	t.Parallel()
	for _, stamp := range []*timestamppb.Timestamp{nil, {Nanos: -1}} {
		if _, err := wire.Timestamp("recorded_at", stamp); err == nil {
			t.Errorf("accepted missing or invalid timestamp: %v", stamp)
		}
	}
	epoch, err := wire.Timestamp("recorded_at", &timestamppb.Timestamp{})
	if err != nil || !epoch.Equal(time.Unix(0, 0)) {
		t.Fatalf("Unix epoch: %v, %v", epoch, err)
	}
	if recorded := wire.Position(domain.Position{}).GetRecordedAt(); recorded != nil {
		t.Fatalf("unset Go time produced a timestamp: %v", recorded)
	}
}
