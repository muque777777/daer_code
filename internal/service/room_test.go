package service

import (
	"context"
	"errors"
	"testing"

	"github.com/heroiclabs/nakama-common/runtime"

	"github.com/muque777777/daer_code/internal/apperr"
)

type testLogger struct{}

func (testLogger) Debug(string, ...interface{})                     {}
func (testLogger) Info(string, ...interface{})                      {}
func (testLogger) Warn(string, ...interface{})                      {}
func (testLogger) Error(string, ...interface{})                     {}
func (testLogger) WithField(string, interface{}) runtime.Logger     { return testLogger{} }
func (testLogger) WithFields(map[string]interface{}) runtime.Logger { return testLogger{} }
func (testLogger) Fields() map[string]interface{}                   { return nil }

type fakeRoomStore struct {
	codes    map[string]string
	bindErr  error
	reserved []string
	released []string
}

func (s *fakeRoomStore) ReserveRoomCode(_ context.Context, code string) (bool, error) {
	if s.codes == nil {
		s.codes = make(map[string]string)
	}
	if _, exists := s.codes[code]; exists {
		return false, nil
	}
	s.codes[code] = ""
	s.reserved = append(s.reserved, code)
	return true, nil
}

func (s *fakeRoomStore) BindRoomCode(_ context.Context, code, matchID string) error {
	if s.bindErr != nil {
		return s.bindErr
	}
	s.codes[code] = matchID
	return nil
}

func (s *fakeRoomStore) RoomMatchID(_ context.Context, code string) (string, error) {
	return s.codes[code], nil
}

func (s *fakeRoomStore) ReleaseRoomReservation(_ context.Context, code string) (bool, error) {
	if _, exists := s.codes[code]; !exists {
		return false, nil
	}
	delete(s.codes, code)
	s.released = append(s.released, code)
	return true, nil
}

func (s *fakeRoomStore) ReleaseRoomBinding(_ context.Context, code, matchID string) (bool, error) {
	if value, exists := s.codes[code]; !exists || value != matchID {
		return false, nil
	}
	delete(s.codes, code)
	s.released = append(s.released, code)
	return true, nil
}

type fakeNakamaModule struct {
	runtime.NakamaModule
	signals []string
}

func (f *fakeNakamaModule) MatchCreate(_ context.Context, _ string, _ map[string]interface{}) (string, error) {
	return "match-1", nil
}

func (f *fakeNakamaModule) MatchSignal(_ context.Context, _ string, data string) (string, error) {
	f.signals = append(f.signals, data)
	return "OK", nil
}

// 房号绑定失败时建房应失败：释放房号、终止 match，且房号可立即复用。
func TestCreateRoomBindFailureReleasesCodeAndTerminatesMatch(t *testing.T) {
	store := &fakeRoomStore{bindErr: errors.New("redis write failed")}
	nk := &fakeNakamaModule{}
	room := &Room{nk: nk, logger: testLogger{}, store: store}

	info, err := room.Create(context.Background(), "owner-1", CreateRoomInput{GameMode: "classic", Rounds: 1})
	if err == nil {
		t.Fatal("绑定失败应返回错误")
	}
	if info != nil {
		t.Fatalf("绑定失败不应返回房间信息: %+v", info)
	}
	var appErr *apperr.Error
	if !errors.As(err, &appErr) || appErr.Code != apperr.CodeInternal {
		t.Fatalf("错误码应为 %s，实际 %v", apperr.CodeInternal, err)
	}
	if len(store.reserved) != 1 {
		t.Fatalf("应只预留一个房号，实际 %v", store.reserved)
	}
	code := store.reserved[0]
	if len(store.released) != 1 || store.released[0] != code {
		t.Fatalf("绑定失败应释放房号 %s，实际 %v", code, store.released)
	}
	if len(nk.signals) != 1 || nk.signals[0] != "terminate" {
		t.Fatalf("绑定失败应终止 match，实际信号 %v", nk.signals)
	}

	// 房号已释放，可立即复用。
	ok, err := store.ReserveRoomCode(context.Background(), code)
	if err != nil || !ok {
		t.Fatalf("房号 %s 应可立即复用: ok=%v err=%v", code, ok, err)
	}
}
