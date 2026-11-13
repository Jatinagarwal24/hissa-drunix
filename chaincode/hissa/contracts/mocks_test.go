package contracts

import (
	"crypto/x509"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hyperledger/fabric-chaincode-go/pkg/cid"
	"github.com/hyperledger/fabric-chaincode-go/shim"
	"github.com/hyperledger/fabric-protos-go/ledger/queryresult"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// mockStub is an in-memory world state implementing the slice of
// ChaincodeStubInterface the contracts actually use. Unused methods come from
// the embedded nil interface and panic if ever called, which is what we want
// in a test.
type mockStub struct {
	shim.ChaincodeStubInterface
	state     map[string][]byte
	private   map[string][]byte
	transient map[string][]byte
	events    map[string][]byte
	txTime    time.Time
	txCounter int
}

func newMockStub() *mockStub {
	return &mockStub{
		state:     map[string][]byte{},
		private:   map[string][]byte{},
		transient: map[string][]byte{},
		events:    map[string][]byte{},
		txTime:    time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC),
	}
}

func (m *mockStub) GetState(key string) ([]byte, error) {
	return m.state[key], nil
}

func (m *mockStub) PutState(key string, value []byte) error {
	m.state[key] = value
	return nil
}

func (m *mockStub) DelState(key string) error {
	delete(m.state, key)
	return nil
}

func (m *mockStub) CreateCompositeKey(objectType string, attrs []string) (string, error) {
	key := "\x00" + objectType + "\x00"
	for _, a := range attrs {
		key += a + "\x00"
	}
	return key, nil
}

func (m *mockStub) GetStateByPartialCompositeKey(objectType string, attrs []string) (shim.StateQueryIteratorInterface, error) {
	prefix, _ := m.CreateCompositeKey(objectType, attrs)
	var keys []string
	for k := range m.state {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var kvs []*queryresult.KV
	for _, k := range keys {
		kvs = append(kvs, &queryresult.KV{Key: k, Value: m.state[k]})
	}
	return &mockIterator{kvs: kvs}, nil
}

func (m *mockStub) GetTxTimestamp() (*timestamppb.Timestamp, error) {
	return timestamppb.New(m.txTime), nil
}

func (m *mockStub) GetTxID() string {
	m.txCounter++
	return fmt.Sprintf("tx-%04d", m.txCounter)
}

func (m *mockStub) GetTransient() (map[string][]byte, error) {
	return m.transient, nil
}

func (m *mockStub) PutPrivateData(collection, key string, value []byte) error {
	m.private[collection+"|"+key] = value
	return nil
}

func (m *mockStub) GetPrivateData(collection, key string) ([]byte, error) {
	return m.private[collection+"|"+key], nil
}

func (m *mockStub) SetEvent(name string, payload []byte) error {
	m.events[name] = payload
	return nil
}

type mockIterator struct {
	kvs []*queryresult.KV
	pos int
}

func (it *mockIterator) HasNext() bool { return it.pos < len(it.kvs) }

func (it *mockIterator) Next() (*queryresult.KV, error) {
	kv := it.kvs[it.pos]
	it.pos++
	return kv, nil
}

func (it *mockIterator) Close() error { return nil }

// mockIdentity returns a fixed MSP ID for the caller.
type mockIdentity struct {
	cid.ClientIdentity
	msp string
}

func (m *mockIdentity) GetMSPID() (string, error) { return m.msp, nil }
func (m *mockIdentity) GetID() (string, error)    { return "user@" + m.msp, nil }
func (m *mockIdentity) GetX509Certificate() (*x509.Certificate, error) {
	return nil, nil
}

// mockContext binds a shared stub to a per-call identity, so one test can
// switch organisations between transactions the way real clients do.
type mockContext struct {
	stub *mockStub
	msp  string
}

func (m *mockContext) GetStub() shim.ChaincodeStubInterface { return m.stub }
func (m *mockContext) GetClientIdentity() cid.ClientIdentity {
	return &mockIdentity{msp: m.msp}
}

// as returns a context for the same ledger acting as a different org.
func (m *mockContext) as(msp string) *mockContext {
	return &mockContext{stub: m.stub, msp: msp}
}
