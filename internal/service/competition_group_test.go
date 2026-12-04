package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"testing"
	"time"

	nakamaapi "github.com/heroiclabs/nakama-common/api"
	"github.com/heroiclabs/nakama-common/runtime"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/muque777777/daer_code/internal/apperr"
	"github.com/muque777777/daer_code/pkg/database"
)

type fakeCompetitionStore struct {
	codes        map[string]string
	denyReserve  int
	reserveCalls int
	entries      []database.CompetitionLeaderboardEntry
}

func newFakeCompetitionStore() *fakeCompetitionStore {
	return &fakeCompetitionStore{codes: map[string]string{}}
}

func (f *fakeCompetitionStore) ReserveGroupCode(_ context.Context, code string) (bool, error) {
	f.reserveCalls++
	if f.denyReserve > 0 {
		f.denyReserve--
		return false, nil
	}
	if _, ok := f.codes[code]; ok {
		return false, nil
	}
	f.codes[code] = ""
	return true, nil
}

func (f *fakeCompetitionStore) SetGroupCodeGroupID(_ context.Context, code, groupID string) error {
	if _, ok := f.codes[code]; !ok {
		return fmt.Errorf("code %s not reserved", code)
	}
	f.codes[code] = groupID
	return nil
}

func (f *fakeCompetitionStore) ReleaseGroupCode(_ context.Context, code string) error {
	delete(f.codes, code)
	return nil
}

func (f *fakeCompetitionStore) GroupIDByCode(_ context.Context, code string) (string, error) {
	groupID, ok := f.codes[code]
	if !ok || groupID == "" {
		return "", database.ErrGroupCodeNotFound
	}
	return groupID, nil
}

func (f *fakeCompetitionStore) CompetitionLeaderboard(_ context.Context, _ string, _, _ time.Time) ([]database.CompetitionLeaderboardEntry, error) {
	return f.entries, nil
}

type fakeGroup struct {
	id       string
	name     string
	creator  string
	created  time.Time
	metadata map[string]interface{}
	edges    map[string]int
}

type fakeGroups struct {
	items      map[string]*fakeGroup
	nextID     int
	createErr  error
	joinCalls  int
	leaveCalls int
	addCalls   int
	kickCalls  int
	deleted    []string
}

func newFakeGroups() *fakeGroups {
	return &fakeGroups{items: map[string]*fakeGroup{}}
}

func (f *fakeGroups) GroupCreate(_ context.Context, _, name, creatorID, _, _, _ string, _ bool, metadata map[string]interface{}, _ int) (*nakamaapi.Group, error) {
	if f.createErr != nil {
		return nil, f.createErr
	}
	f.nextID++
	group := &fakeGroup{
		id:       fmt.Sprintf("group-%d", f.nextID),
		name:     name,
		creator:  creatorID,
		created:  time.Unix(1700000000+int64(f.nextID), 0),
		metadata: metadata,
		edges:    map[string]int{creatorID: groupStateSuperadmin},
	}
	f.items[group.id] = group
	return group.proto(), nil
}

func (f *fakeGroups) GroupsGetId(_ context.Context, groupIDs []string) ([]*nakamaapi.Group, error) {
	var out []*nakamaapi.Group
	for _, id := range groupIDs {
		if group, ok := f.items[id]; ok {
			out = append(out, group.proto())
		}
	}
	return out, nil
}

func (f *fakeGroups) GroupUpdate(_ context.Context, id, _, name, creatorID, _, _, _ string, _ bool, metadata map[string]interface{}, _ int) error {
	group, ok := f.items[id]
	if !ok {
		return fmt.Errorf("group %s not found", id)
	}
	group.name = name
	group.creator = creatorID
	group.metadata = metadata
	return nil
}

func (f *fakeGroups) GroupDelete(_ context.Context, id string) error {
	delete(f.items, id)
	f.deleted = append(f.deleted, id)
	return nil
}

func (f *fakeGroups) GroupUserJoin(_ context.Context, groupID, userID, _ string) error {
	group, ok := f.items[groupID]
	if !ok {
		return fmt.Errorf("group %s not found", groupID)
	}
	f.joinCalls++
	group.edges[userID] = groupStateJoinReq
	return nil
}

func (f *fakeGroups) GroupUserLeave(_ context.Context, groupID, userID, _ string) error {
	group, ok := f.items[groupID]
	if !ok {
		return fmt.Errorf("group %s not found", groupID)
	}
	f.leaveCalls++
	delete(group.edges, userID)
	return nil
}

func (f *fakeGroups) GroupUsersAdd(_ context.Context, _, groupID string, userIDs []string) error {
	group, ok := f.items[groupID]
	if !ok {
		return fmt.Errorf("group %s not found", groupID)
	}
	f.addCalls++
	for _, id := range userIDs {
		group.edges[id] = groupStateMember
	}
	return nil
}

func (f *fakeGroups) GroupUsersKick(_ context.Context, _, groupID string, userIDs []string) error {
	group, ok := f.items[groupID]
	if !ok {
		return fmt.Errorf("group %s not found", groupID)
	}
	f.kickCalls++
	for _, id := range userIDs {
		delete(group.edges, id)
	}
	return nil
}

func (f *fakeGroups) GroupUsersList(_ context.Context, groupID string, _ int, state *int, _ string) ([]*nakamaapi.GroupUserList_GroupUser, string, error) {
	group, ok := f.items[groupID]
	if !ok {
		return nil, "", fmt.Errorf("group %s not found", groupID)
	}
	users := make([]string, 0, len(group.edges))
	for id := range group.edges {
		users = append(users, id)
	}
	sort.Strings(users)

	var out []*nakamaapi.GroupUserList_GroupUser
	for _, id := range users {
		userState := group.edges[id]
		if state != nil && *state != userState {
			continue
		}
		out = append(out, &nakamaapi.GroupUserList_GroupUser{
			User:  &nakamaapi.User{Id: id},
			State: wrapperspb.Int32(int32(userState)),
		})
	}
	return out, "", nil
}

func (f *fakeGroups) UserGroupsList(_ context.Context, userID string, _ int, _ *int, _ string) ([]*nakamaapi.UserGroupList_UserGroup, string, error) {
	var out []*nakamaapi.UserGroupList_UserGroup
	for _, group := range f.items {
		if state, ok := group.edges[userID]; ok {
			out = append(out, &nakamaapi.UserGroupList_UserGroup{
				Group: group.proto(),
				State: wrapperspb.Int32(int32(state)),
			})
		}
	}
	return out, "", nil
}

func (f *fakeGroups) StorageRead(_ context.Context, reads []*runtime.StorageRead) ([]*nakamaapi.StorageObject, error) {
	var out []*nakamaapi.StorageObject
	for _, read := range reads {
		if read.Collection != storageCollectionProfile {
			continue
		}
		value, _ := json.Marshal(map[string]string{"nickname": "nick-" + read.UserID})
		out = append(out, &nakamaapi.StorageObject{
			Collection: read.Collection,
			Key:        read.Key,
			UserId:     read.UserID,
			Value:      string(value),
		})
	}
	return out, nil
}

func (g *fakeGroup) proto() *nakamaapi.Group {
	meta, _ := json.Marshal(g.metadata)
	return &nakamaapi.Group{
		Id:         g.id,
		CreatorId:  g.creator,
		Name:       g.name,
		Metadata:   string(meta),
		EdgeCount:  int32(len(g.edges)),
		CreateTime: timestamppb.New(g.created),
	}
}

func newTestCompetition(groups *fakeGroups, store *fakeCompetitionStore) *Competition {
	return &Competition{store: store, groups: groups}
}

func requireAppErr(t *testing.T, err error, code string) {
	t.Helper()
	var appErr *apperr.Error
	if !errors.As(err, &appErr) {
		t.Fatalf("err = %v, want apperr %s", err, code)
	}
	if appErr.Code != code {
		t.Fatalf("err code = %s, want %s", appErr.Code, code)
	}
}

func TestCompetitionCreateBindsCodeToGroup(t *testing.T) {
	groups, store := newFakeGroups(), newFakeCompetitionStore()
	svc := newTestCompetition(groups, store)

	comp, err := svc.Create(context.Background(), "u1")
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}
	if len(comp.CompetitionID) != competitionIDDigits {
		t.Fatalf("code = %q, want 6 digits", comp.CompetitionID)
	}
	groupID, err := store.GroupIDByCode(context.Background(), comp.CompetitionID)
	if err != nil {
		t.Fatalf("GroupIDByCode error: %v", err)
	}
	group := groups.items[groupID]
	if group == nil {
		t.Fatal("group not created")
	}
	if group.name != comp.CompetitionID || group.creator != "u1" {
		t.Fatalf("group = %+v, want name=code creator=u1", group)
	}
	if group.edges["u1"] != groupStateSuperadmin {
		t.Fatalf("creator state = %d, want superadmin", group.edges["u1"])
	}
}

func TestCompetitionCreateRetriesReservedCode(t *testing.T) {
	groups, store := newFakeGroups(), newFakeCompetitionStore()
	store.denyReserve = 1
	svc := newTestCompetition(groups, store)

	if _, err := svc.Create(context.Background(), "u1"); err != nil {
		t.Fatalf("Create error: %v", err)
	}
	if store.reserveCalls != 2 {
		t.Fatalf("reserve calls = %d, want 2", store.reserveCalls)
	}
}

func TestCompetitionApplyAndReview(t *testing.T) {
	groups, store := newFakeGroups(), newFakeCompetitionStore()
	svc := newTestCompetition(groups, store)
	comp, _ := svc.Create(context.Background(), "u1")

	status, err := svc.Apply(context.Background(), "u2", comp.CompetitionID)
	if err != nil || status != "pending" {
		t.Fatalf("Apply = %q, %v, want pending", status, err)
	}
	if groups.items[store.codes[comp.CompetitionID]].edges["u2"] != groupStateJoinReq {
		t.Fatal("join request not created")
	}
	list, err := svc.List(context.Background(), "u1")
	if err != nil || len(list) != 1 {
		t.Fatalf("List = %d, %v, want 1", len(list), err)
	}
	if list[0].MemberCount != 1 || list[0].PendingCount != 1 {
		t.Fatalf("list counts = member:%d pending:%d, want 1/1", list[0].MemberCount, list[0].PendingCount)
	}

	status, err = svc.Review(context.Background(), "u1", comp.CompetitionID, "u2", true)
	if err != nil || status != "active" {
		t.Fatalf("Review approve = %q, %v, want active", status, err)
	}
	if groups.items[store.codes[comp.CompetitionID]].edges["u2"] != groupStateMember {
		t.Fatal("member not added")
	}

	if _, err = svc.Apply(context.Background(), "u3", comp.CompetitionID); err != nil {
		t.Fatalf("Apply u3 error: %v", err)
	}
	status, err = svc.Review(context.Background(), "u1", comp.CompetitionID, "u3", false)
	if err != nil || status != "rejected" {
		t.Fatalf("Review reject = %q, %v, want rejected", status, err)
	}
	if _, ok := groups.items[store.codes[comp.CompetitionID]].edges["u3"]; ok {
		t.Fatal("rejected user still in group")
	}
}

func TestCompetitionReviewRequiresOwner(t *testing.T) {
	groups, store := newFakeGroups(), newFakeCompetitionStore()
	svc := newTestCompetition(groups, store)
	comp, _ := svc.Create(context.Background(), "u1")
	if _, err := svc.Apply(context.Background(), "u2", comp.CompetitionID); err != nil {
		t.Fatalf("Apply error: %v", err)
	}

	_, err := svc.Review(context.Background(), "u2", comp.CompetitionID, "u2", true)
	requireAppErr(t, err, apperr.CodeCompetitionForbidden)
}

func TestCompetitionLeaveAndRemove(t *testing.T) {
	groups, store := newFakeGroups(), newFakeCompetitionStore()
	svc := newTestCompetition(groups, store)
	comp, _ := svc.Create(context.Background(), "u1")
	if err := groups.GroupUsersAdd(context.Background(), "u1", store.codes[comp.CompetitionID], []string{"u2", "u3"}); err != nil {
		t.Fatalf("seed members: %v", err)
	}

	if err := svc.Leave(context.Background(), "u1", comp.CompetitionID); err == nil {
		t.Fatal("owner leave should fail")
	}
	if err := svc.Leave(context.Background(), "u2", comp.CompetitionID); err != nil {
		t.Fatalf("Leave error: %v", err)
	}
	if _, ok := groups.items[store.codes[comp.CompetitionID]].edges["u2"]; ok {
		t.Fatal("u2 still in group")
	}

	if err := svc.RemoveMember(context.Background(), "u1", comp.CompetitionID, "u1"); err == nil {
		t.Fatal("remove self should fail")
	}
	if err := svc.RemoveMember(context.Background(), "u1", comp.CompetitionID, "u3"); err != nil {
		t.Fatalf("RemoveMember error: %v", err)
	}
	if _, ok := groups.items[store.codes[comp.CompetitionID]].edges["u3"]; ok {
		t.Fatal("u3 still in group")
	}
}

func TestCompetitionEndHidesCompetition(t *testing.T) {
	groups, store := newFakeGroups(), newFakeCompetitionStore()
	svc := newTestCompetition(groups, store)
	comp, _ := svc.Create(context.Background(), "u1")

	list, err := svc.List(context.Background(), "u1")
	if err != nil || len(list) != 1 {
		t.Fatalf("List = %d, %v, want 1", len(list), err)
	}
	if err = svc.End(context.Background(), "u1", comp.CompetitionID); err != nil {
		t.Fatalf("End error: %v", err)
	}
	list, err = svc.List(context.Background(), "u1")
	if err != nil || len(list) != 0 {
		t.Fatalf("List after end = %d, %v, want 0", len(list), err)
	}
	if _, _, _, err = svc.Detail(context.Background(), "u1", comp.CompetitionID); err == nil {
		t.Fatal("Detail after end should fail")
	}
	requireAppErr(t, svc.RequireActiveMember(context.Background(), comp.CompetitionID, "u1"), apperr.CodeCompetitionMemberRequired)
}

func TestCompetitionListRolesAndFilter(t *testing.T) {
	groups, store := newFakeGroups(), newFakeCompetitionStore()
	svc := newTestCompetition(groups, store)

	owned, _ := svc.Create(context.Background(), "u1")
	other, _ := svc.Create(context.Background(), "u2")
	if _, err := svc.Apply(context.Background(), "u1", other.CompetitionID); err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if _, err := groups.GroupCreate(context.Background(), "u1", "chat-group", "u1", "", "", "", true,
		map[string]interface{}{"kind": "other"}, 0); err != nil {
		t.Fatalf("create non-competition group: %v", err)
	}

	list, err := svc.List(context.Background(), "u1")
	if err != nil {
		t.Fatalf("List error: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("List len = %d, want 2", len(list))
	}
	roles := map[string]string{}
	for _, item := range list {
		roles[item.CompetitionID] = item.MyRole
	}
	if roles[owned.CompetitionID] != "owner" || roles[other.CompetitionID] != "applicant" {
		t.Fatalf("roles = %+v", roles)
	}
}

func TestCompetitionDetailMembersAndPending(t *testing.T) {
	groups, store := newFakeGroups(), newFakeCompetitionStore()
	svc := newTestCompetition(groups, store)
	comp, _ := svc.Create(context.Background(), "u1")
	if _, err := svc.Apply(context.Background(), "u2", comp.CompetitionID); err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if err := groups.GroupUsersAdd(context.Background(), "u1", store.codes[comp.CompetitionID], []string{"u3"}); err != nil {
		t.Fatalf("seed member: %v", err)
	}

	summary, members, pending, err := svc.Detail(context.Background(), "u1", comp.CompetitionID)
	if err != nil {
		t.Fatalf("Detail error: %v", err)
	}
	if summary.MyRole != "owner" || summary.MemberCount != 2 || len(members) != 2 || len(pending) != 1 {
		t.Fatalf("summary=%+v members=%d pending=%d", summary, len(members), len(pending))
	}
	if members[0].Nickname == "" || pending[0].Nickname == "" {
		t.Fatal("nickname should be loaded from profile storage")
	}

	if _, _, _, err = svc.Detail(context.Background(), "u9", comp.CompetitionID); err == nil {
		t.Fatal("non-member detail should fail")
	}
}

func TestCompetitionRequireActiveMember(t *testing.T) {
	groups, store := newFakeGroups(), newFakeCompetitionStore()
	svc := newTestCompetition(groups, store)
	if err := svc.RequireActiveMember(context.Background(), "", "u1"); err != nil {
		t.Fatalf("empty competition should pass: %v", err)
	}
	comp, _ := svc.Create(context.Background(), "u1")
	if err := svc.RequireActiveMember(context.Background(), comp.CompetitionID, "u1"); err != nil {
		t.Fatalf("owner should be active: %v", err)
	}
	requireAppErr(t, svc.RequireActiveMember(context.Background(), comp.CompetitionID, "u2"), apperr.CodeCompetitionMemberRequired)
}

func TestCompetitionLeaderboardRequiresOwner(t *testing.T) {
	groups, store := newFakeGroups(), newFakeCompetitionStore()
	svc := newTestCompetition(groups, store)
	comp, _ := svc.Create(context.Background(), "u1")
	store.entries = []database.CompetitionLeaderboardEntry{{UserID: "u1", NetScore: 10}}

	if _, err := svc.Leaderboard(context.Background(), "u2", comp.CompetitionID, time.Now().Add(-time.Hour), time.Now()); err == nil {
		t.Fatal("non-owner leaderboard should fail")
	}
	entries, err := svc.Leaderboard(context.Background(), "u1", comp.CompetitionID, time.Now().Add(-time.Hour), time.Now())
	if err != nil || len(entries) != 1 {
		t.Fatalf("Leaderboard = %d, %v, want 1", len(entries), err)
	}
}
