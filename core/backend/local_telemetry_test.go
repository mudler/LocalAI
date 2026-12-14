package backend

import (
	"testing"

	"github.com/mudler/LocalAI/core/services/hosttelemetry"
	"github.com/mudler/LocalAI/pkg/grpc"
	"github.com/mudler/LocalAI/pkg/grpc/proto"
)

type localBackendStub struct{ grpc.Backend }

type remoteBackendStub struct{ grpc.Backend }

func (remoteBackendStub) IsRemoteNode() bool { return true }

// wrapperStub is a decorator, as the loader adds around a client.
type wrapperStub struct{ grpc.Backend }

func (w wrapperStub) Unwrap() grpc.Backend { return w.Backend }

func TestLocalMeasureRecordsLocalRequests(t *testing.T) {
	const model = "local-measure-model-a"
	m := startLocalMeasure(localBackendStub{}, model, false)
	if m == nil {
		t.Fatal("a local backend must be measured")
	}
	m.reply(&proto.Reply{Message: []byte("x"), Tokens: 10, TimingTokenGeneration: 500}, false)
	m.done()

	if hosttelemetry.Local().ModelTokensPerSecond(hosttelemetry.LocalID, model) == nil {
		t.Fatal("expected a rate for the local model")
	}
	tel := hosttelemetry.Local().Telemetry(hosttelemetry.LocalID)
	if tel == nil || tel.TokensPerSecond == nil {
		t.Fatal("expected machine telemetry")
	}
}

func TestLocalMeasureSkipsRemoteNodes(t *testing.T) {
	const model = "local-measure-model-b"
	for name, b := range map[string]grpc.Backend{
		"direct":  remoteBackendStub{},
		"wrapped": wrapperStub{Backend: remoteBackendStub{}},
	} {
		m := startLocalMeasure(b, model, false)
		if m != nil {
			t.Fatalf("%s: a worker node request must not be measured here", name)
		}
		// A nil measure is safe to use.
		m.reply(&proto.Reply{Tokens: 10, TimingTokenGeneration: 500}, false)
		m.done()
	}
	if hosttelemetry.Local().ModelTokensPerSecond(hosttelemetry.LocalID, model) != nil {
		t.Fatal("nothing must be recorded for a remote backend")
	}
}

func TestLocalMeasureWithoutTimingRecordsNothing(t *testing.T) {
	const model = "local-measure-model-c"
	m := startLocalMeasure(localBackendStub{}, model, false)
	m.reply(&proto.Reply{Message: []byte("x")}, false)
	m.done()
	if hosttelemetry.Local().ModelTokensPerSecond(hosttelemetry.LocalID, model) != nil {
		t.Fatal("a reply without timing must give no rate")
	}
}
