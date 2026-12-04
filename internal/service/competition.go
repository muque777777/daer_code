package service

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"math/big"
	"sort"
	"strings"
	"time"

	nakamaapi "github.com/heroiclabs/nakama-common/api"
	"github.com/heroiclabs/nakama-common/runtime"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/muque777777/daer_code/internal/apperr"
	"github.com/muque777777/daer_code/pkg/database"
)

const (
	competitionIDDigits  = 6
	competitionIDMin     = 100000
	competitionIDSpan    = 900000
	competitionIDRetries = 10
	// CompetitionQueryWindow 是历史与排行榜允许查询的最大时间窗口。
	CompetitionQueryWindow = 30 * 24 * time.Hour

	competitionMetaKind = "competition"
	competitionLangTag  = "zh"
	// competitionGroupMaxCount 是 Nakama Group 的成员上限，比赛业务不限制人数，取足够大的值。
	competitionGroupMaxCount = 10000

	groupStateSuperadmin = 0
	groupStateAdmin      = 1
	groupStateMember     = 2
	groupStateJoinReq    = 3

	groupListPageSize = 100
	groupListMaxPages = 100
)

// competitionGroups 是比赛需要的 Nakama 群组能力，便于单元测试替换。
type competitionGroups interface {
	GroupsGetId(ctx context.Context, groupIDs []string) ([]*nakamaapi.Group, error)
	GroupCreate(ctx context.Context, userID, name, creatorID, langTag, description, avatarURL string, open bool, metadata map[string]interface{}, maxCount int) (*nakamaapi.Group, error)
	GroupUpdate(ctx context.Context, id, userID, name, creatorID, langTag, description, avatarURL string, open bool, metadata map[string]interface{}, maxCount int) error
	GroupDelete(ctx context.Context, id string) error
	GroupUserJoin(ctx context.Context, groupID, userID, username string) error
	GroupUserLeave(ctx context.Context, groupID, userID, username string) error
	GroupUsersAdd(ctx context.Context, callerID, groupID string, userIDs []string) error
	GroupUsersKick(ctx context.Context, callerID, groupID string, userIDs []string) error
	GroupUsersList(ctx context.Context, id string, limit int, state *int, cursor string) ([]*nakamaapi.GroupUserList_GroupUser, string, error)
	UserGroupsList(ctx context.Context, userID string, limit int, state *int, cursor string) ([]*nakamaapi.UserGroupList_UserGroup, string, error)
	StorageRead(ctx context.Context, reads []*runtime.StorageRead) ([]*nakamaapi.StorageObject, error)
}

// competitionStore 是比赛需要的本地存储能力，便于单元测试替换。
type competitionStore interface {
	ReserveGroupCode(ctx context.Context, code string) (bool, error)
	SetGroupCodeGroupID(ctx context.Context, code, groupID string) error
	ReleaseGroupCode(ctx context.Context, code string) error
	GroupIDByCode(ctx context.Context, code string) (string, error)
	CompetitionLeaderboard(ctx context.Context, competitionID string, start, end time.Time) ([]database.CompetitionLeaderboardEntry, error)
}

// Competition 把比赛映射为 Nakama Group，比赛码只作为对外展示与查询键。
type Competition struct {
	store   competitionStore
	profile *Profile
	groups  competitionGroups
	logger  runtime.Logger
}

func NewCompetition(store *database.Store, profile *Profile, nk runtime.NakamaModule, logger runtime.Logger) *Competition {
	return &Competition{store: store, profile: profile, groups: nk, logger: logger}
}

type competitionMeta struct {
	Kind  string `json:"kind"`
	Code  string `json:"code"`
	Ended bool   `json:"ended,omitempty"`
}

// Create 创建比赛：先预占 6 位码，再创建 closed Group，创建者自动成为 superadmin。
func (s *Competition) Create(ctx context.Context, ownerID string) (*database.Competition, error) {
	for i := 0; i < competitionIDRetries; i++ {
		code, err := randomCompetitionID()
		if err != nil {
			return nil, apperr.Errorf(apperr.CodeInternal, "生成比赛 ID 失败: %v", err)
		}
		reserved, err := s.store.ReserveGroupCode(ctx, code)
		if err != nil {
			return nil, apperr.Errorf(apperr.CodeInternal, "预留比赛 ID 失败: %v", err)
		}
		if !reserved {
			continue
		}

		group, err := s.groups.GroupCreate(ctx, ownerID, code, ownerID, competitionLangTag, "", "", false,
			competitionMetadata(code, false), competitionGroupMaxCount)
		if err != nil {
			_ = s.store.ReleaseGroupCode(ctx, code)
			s.warn("create competition group %s failed: %v", code, err)
			continue
		}
		if err = s.store.SetGroupCodeGroupID(ctx, code, group.GetId()); err != nil {
			_ = s.groups.GroupDelete(ctx, group.GetId())
			_ = s.store.ReleaseGroupCode(ctx, code)
			return nil, apperr.Errorf(apperr.CodeInternal, "保存比赛群组失败: %v", err)
		}

		createdAt := time.Now()
		if group.GetCreateTime() != nil {
			createdAt = group.GetCreateTime().AsTime()
		}
		return &database.Competition{CompetitionID: code, OwnerID: ownerID, CreatedAt: createdAt}, nil
	}
	return nil, apperr.New(apperr.CodeInternal, "比赛 ID 分配失败")
}

// End 结束比赛；仅拥有者可操作，结束后在业务接口中不可见。
func (s *Competition) End(ctx context.Context, ownerID, competitionID string) error {
	if strings.TrimSpace(competitionID) == "" {
		return apperr.New(apperr.CodeInvalidArgument, "competition_id is required")
	}
	group, meta, err := s.resolveActiveGroup(ctx, competitionID)
	if err != nil {
		return err
	}
	state, err := s.groupUserState(ctx, group.GetId(), ownerID)
	if err != nil {
		return apperr.Errorf(apperr.CodeInternal, "读取比赛成员失败: %v", err)
	}
	if state != groupStateSuperadmin {
		return apperr.New(apperr.CodeCompetitionForbidden, "只有比赛拥有者可以结束比赛")
	}

	meta.Ended = true
	meta.Code = competitionCode(group, meta)
	if err = s.groups.GroupUpdate(ctx, group.GetId(), ownerID, group.GetName(), group.GetCreatorId(),
		group.GetLangTag(), group.GetDescription(), group.GetAvatarUrl(), false,
		competitionMetadataMap(meta), int(group.GetMaxCount())); err != nil {
		return apperr.Errorf(apperr.CodeInternal, "结束比赛失败: %v", err)
	}
	return nil
}

// Apply 申请加入比赛；closed Group 会把申请记录为 join request。
func (s *Competition) Apply(ctx context.Context, userID, competitionID string) (string, error) {
	if strings.TrimSpace(competitionID) == "" {
		return "", apperr.New(apperr.CodeInvalidArgument, "competition_id is required")
	}
	group, _, err := s.resolveActiveGroup(ctx, competitionID)
	if err != nil {
		return "", err
	}
	state, err := s.groupUserState(ctx, group.GetId(), userID)
	if err != nil {
		return "", apperr.Errorf(apperr.CodeInternal, "读取比赛成员失败: %v", err)
	}
	switch {
	case isActiveGroupState(state):
		return "active", nil
	case state == groupStateJoinReq:
		return "pending", nil
	}

	if err = s.groups.GroupUserJoin(ctx, group.GetId(), userID, s.joinUsername(ctx, userID)); err != nil {
		if current, stateErr := s.groupUserState(ctx, group.GetId(), userID); stateErr == nil {
			if isActiveGroupState(current) {
				return "active", nil
			}
			if current == groupStateJoinReq {
				return "pending", nil
			}
		}
		return "", apperr.Errorf(apperr.CodeInternal, "提交比赛申请失败: %v", err)
	}
	return "pending", nil
}

// Review 拥有者同意或拒绝申请。
func (s *Competition) Review(ctx context.Context, ownerID, competitionID, userID string, approve bool) (string, error) {
	group, _, err := s.resolveActiveGroup(ctx, competitionID)
	if err != nil {
		return "", err
	}
	ownerState, err := s.groupUserState(ctx, group.GetId(), ownerID)
	if err != nil {
		return "", apperr.Errorf(apperr.CodeInternal, "读取比赛成员失败: %v", err)
	}
	if ownerState != groupStateSuperadmin {
		return "", apperr.New(apperr.CodeCompetitionForbidden, "只有比赛拥有者可以审批申请")
	}
	targetState, err := s.groupUserState(ctx, group.GetId(), userID)
	if err != nil {
		return "", apperr.Errorf(apperr.CodeInternal, "读取比赛成员失败: %v", err)
	}

	if approve {
		if isActiveGroupState(targetState) {
			return "active", nil
		}
		if targetState != groupStateJoinReq {
			if targetState < 0 {
				return "", apperr.New(apperr.CodeCompetitionMemberRequired, "该用户不是比赛成员")
			}
			return "", apperr.New(apperr.CodeInvalidArgument, "该申请已被处理")
		}
		if err = s.groups.GroupUsersAdd(ctx, ownerID, group.GetId(), []string{userID}); err != nil {
			if current, stateErr := s.groupUserState(ctx, group.GetId(), userID); stateErr == nil && isActiveGroupState(current) {
				return "active", nil
			}
			return "", apperr.Errorf(apperr.CodeInternal, "通过比赛申请失败: %v", err)
		}
		return "active", nil
	}

	if targetState == groupStateJoinReq {
		if err = s.groups.GroupUsersKick(ctx, ownerID, group.GetId(), []string{userID}); err != nil {
			if current, stateErr := s.groupUserState(ctx, group.GetId(), userID); stateErr == nil && current < 0 {
				return "rejected", nil
			}
			return "", apperr.Errorf(apperr.CodeInternal, "拒绝比赛申请失败: %v", err)
		}
		return "rejected", nil
	}
	if targetState < 0 {
		return "", apperr.New(apperr.CodeCompetitionMemberRequired, "该用户不是比赛成员")
	}
	return "", apperr.New(apperr.CodeInvalidArgument, "该申请已被处理")
}

// Leave 成员主动退出比赛；拥有者不能退出。
func (s *Competition) Leave(ctx context.Context, userID, competitionID string) error {
	group, _, err := s.resolveActiveGroup(ctx, competitionID)
	if err != nil {
		return err
	}
	state, err := s.groupUserState(ctx, group.GetId(), userID)
	if err != nil {
		return apperr.Errorf(apperr.CodeInternal, "读取比赛成员失败: %v", err)
	}
	switch {
	case state == groupStateSuperadmin:
		return apperr.New(apperr.CodeCompetitionForbidden, "拥有者不能退出比赛，只能结束比赛")
	case state == groupStateJoinReq:
		return apperr.New(apperr.CodeCompetitionNotFound, "比赛不存在或已结束")
	case !isActiveGroupState(state):
		return apperr.New(apperr.CodeCompetitionMemberRequired, "该用户不是比赛成员")
	}

	if err = s.groups.GroupUserLeave(ctx, group.GetId(), userID, s.joinUsername(ctx, userID)); err != nil {
		if current, stateErr := s.groupUserState(ctx, group.GetId(), userID); stateErr == nil && current < 0 {
			return nil
		}
		return apperr.Errorf(apperr.CodeInternal, "退出比赛失败: %v", err)
	}
	return nil
}

// RemoveMember 拥有者移除成员。
func (s *Competition) RemoveMember(ctx context.Context, ownerID, competitionID, userID string) error {
	group, _, err := s.resolveActiveGroup(ctx, competitionID)
	if err != nil {
		return err
	}
	ownerState, err := s.groupUserState(ctx, group.GetId(), ownerID)
	if err != nil {
		return apperr.Errorf(apperr.CodeInternal, "读取比赛成员失败: %v", err)
	}
	if ownerState != groupStateSuperadmin {
		return apperr.New(apperr.CodeCompetitionForbidden, "只有比赛拥有者可以移除成员")
	}
	if userID == ownerID {
		return apperr.New(apperr.CodeInvalidArgument, "不能移除自己")
	}
	targetState, err := s.groupUserState(ctx, group.GetId(), userID)
	if err != nil {
		return apperr.Errorf(apperr.CodeInternal, "读取比赛成员失败: %v", err)
	}
	if !isActiveGroupState(targetState) {
		if targetState < 0 {
			return apperr.New(apperr.CodeCompetitionMemberRequired, "该用户不是比赛成员")
		}
		return apperr.New(apperr.CodeCompetitionNotFound, "比赛不存在或已结束")
	}

	if err = s.groups.GroupUsersKick(ctx, ownerID, group.GetId(), []string{userID}); err != nil {
		if current, stateErr := s.groupUserState(ctx, group.GetId(), userID); stateErr == nil && current < 0 {
			return nil
		}
		return apperr.Errorf(apperr.CodeInternal, "移除比赛成员失败: %v", err)
	}
	return nil
}

// List 查询当前用户可见的比赛：拥有的、已加入的、待审批的；已结束不可见。
func (s *Competition) List(ctx context.Context, userID string) ([]database.CompetitionSummary, error) {
	var list []database.CompetitionSummary
	cursor := ""
	for page := 0; page < groupListMaxPages; page++ {
		items, next, err := s.groups.UserGroupsList(ctx, userID, groupListPageSize, nil, cursor)
		if err != nil {
			return nil, apperr.Errorf(apperr.CodeInternal, "查询比赛失败: %v", err)
		}
		for _, item := range items {
			group := item.GetGroup()
			meta, ok := parseCompetitionMetadata(group.GetMetadata())
			if !ok || meta.Ended {
				continue
			}
			role := competitionRole(groupState(item.GetState()))
			users, err := s.groupUsers(ctx, group.GetId())
			if err != nil {
				return nil, apperr.Errorf(apperr.CodeInternal, "查询比赛成员失败: %v", err)
			}
			memberCount, pendingCount := 0, 0
			for _, user := range users {
				switch groupState(user.GetState()) {
				case groupStateSuperadmin, groupStateAdmin, groupStateMember:
					memberCount++
				case groupStateJoinReq:
					pendingCount++
				}
			}
			if role != "owner" {
				pendingCount = 0
			}
			createdAt := time.Time{}
			if group.GetCreateTime() != nil {
				createdAt = group.GetCreateTime().AsTime()
			}
			list = append(list, database.CompetitionSummary{
				Competition: database.Competition{
					CompetitionID: competitionCode(group, meta),
					OwnerID:       group.GetCreatorId(),
					CreatedAt:     createdAt,
				},
				MyRole:       role,
				MemberCount:  memberCount,
				PendingCount: pendingCount,
			})
		}
		if next == "" || next == cursor {
			break
		}
		cursor = next
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].CreatedAt.Equal(list[j].CreatedAt) {
			return list[i].CompetitionID < list[j].CompetitionID
		}
		return list[i].CreatedAt.After(list[j].CreatedAt)
	})
	return list, nil
}

// Detail 查询比赛详情；owner 额外获得待审批申请。
func (s *Competition) Detail(ctx context.Context, userID, competitionID string) (*database.CompetitionSummary, []database.CompetitionMember, []database.CompetitionMember, error) {
	group, meta, err := s.resolveActiveGroup(ctx, competitionID)
	if err != nil {
		return nil, nil, nil, err
	}
	myState, err := s.groupUserState(ctx, group.GetId(), userID)
	if err != nil {
		return nil, nil, nil, apperr.Errorf(apperr.CodeInternal, "读取比赛成员失败: %v", err)
	}
	if !isActiveGroupState(myState) {
		return nil, nil, nil, apperr.New(apperr.CodeCompetitionNotFound, "比赛不存在或已结束")
	}

	users, err := s.groupUsers(ctx, group.GetId())
	if err != nil {
		return nil, nil, nil, apperr.Errorf(apperr.CodeInternal, "读取比赛成员失败: %v", err)
	}
	var memberIDs, pendingIDs []string
	for _, user := range users {
		switch groupState(user.GetState()) {
		case groupStateSuperadmin, groupStateAdmin, groupStateMember:
			memberIDs = append(memberIDs, user.GetUser().GetId())
		case groupStateJoinReq:
			if myState == groupStateSuperadmin {
				pendingIDs = append(pendingIDs, user.GetUser().GetId())
			}
		}
	}
	nicknames := s.nicknames(ctx, append(append([]string{}, memberIDs...), pendingIDs...))

	createdAt := time.Time{}
	if group.GetCreateTime() != nil {
		createdAt = group.GetCreateTime().AsTime()
	}
	summary := &database.CompetitionSummary{
		Competition: database.Competition{
			CompetitionID: competitionCode(group, meta),
			OwnerID:       group.GetCreatorId(),
			CreatedAt:     createdAt,
		},
		MyRole:       competitionRole(myState),
		MemberCount:  len(memberIDs),
		PendingCount: len(pendingIDs),
	}

	members := make([]database.CompetitionMember, 0, len(memberIDs))
	for _, id := range memberIDs {
		member := database.CompetitionMember{UserID: id, Nickname: nicknames[id], Status: "active"}
		if id == group.GetCreatorId() {
			joined := createdAt
			member.JoinedAt = &joined
		}
		members = append(members, member)
	}
	pending := make([]database.CompetitionMember, 0, len(pendingIDs))
	for _, id := range pendingIDs {
		pending = append(pending, database.CompetitionMember{UserID: id, Nickname: nicknames[id], Status: "pending"})
	}
	return summary, members, pending, nil
}

// Leaderboard 查询比赛排行榜；仅拥有者可见且比赛未结束。
func (s *Competition) Leaderboard(ctx context.Context, ownerID, competitionID string, start, end time.Time) ([]database.CompetitionLeaderboardEntry, error) {
	group, _, err := s.resolveActiveGroup(ctx, competitionID)
	if err != nil {
		return nil, err
	}
	state, err := s.groupUserState(ctx, group.GetId(), ownerID)
	if err != nil {
		return nil, apperr.Errorf(apperr.CodeInternal, "读取比赛成员失败: %v", err)
	}
	if state != groupStateSuperadmin {
		return nil, apperr.New(apperr.CodeCompetitionForbidden, "只有比赛拥有者可以查看排行榜")
	}
	entries, err := s.store.CompetitionLeaderboard(ctx, competitionID, start, end)
	if err != nil {
		return nil, apperr.Errorf(apperr.CodeInternal, "查询排行榜失败: %v", err)
	}
	return entries, nil
}

// RequireActiveMember 校验用户是未结束比赛的有效成员，供建房与进房使用。
func (s *Competition) RequireActiveMember(ctx context.Context, competitionID, userID string) error {
	if strings.TrimSpace(competitionID) == "" {
		return nil
	}
	group, _, err := s.resolveActiveGroup(ctx, competitionID)
	if err != nil {
		var appErr *apperr.Error
		if errors.As(err, &appErr) && appErr.Code == apperr.CodeCompetitionNotFound {
			return apperr.New(apperr.CodeCompetitionMemberRequired, "尚未加入该房间所属的比赛")
		}
		return err
	}
	state, err := s.groupUserState(ctx, group.GetId(), userID)
	if err != nil {
		return apperr.Errorf(apperr.CodeInternal, "校验比赛成员失败: %v", err)
	}
	if !isActiveGroupState(state) {
		return apperr.New(apperr.CodeCompetitionMemberRequired, "尚未加入该房间所属的比赛")
	}
	return nil
}

// IsActiveCompetitionMember 供房间 Match 校验进房者是否为未结束比赛的有效成员。
func (s *Competition) IsActiveCompetitionMember(ctx context.Context, competitionID, userID string) (bool, error) {
	if strings.TrimSpace(competitionID) == "" {
		return true, nil
	}
	group, _, err := s.resolveActiveGroup(ctx, competitionID)
	if err != nil {
		var appErr *apperr.Error
		if errors.As(err, &appErr) && appErr.Code == apperr.CodeCompetitionNotFound {
			return false, nil
		}
		return false, err
	}
	state, err := s.groupUserState(ctx, group.GetId(), userID)
	if err != nil {
		return false, err
	}
	return isActiveGroupState(state), nil
}

func (s *Competition) resolveGroup(ctx context.Context, code string) (*nakamaapi.Group, competitionMeta, error) {
	groupID, err := s.store.GroupIDByCode(ctx, code)
	if errors.Is(err, database.ErrGroupCodeNotFound) {
		return nil, competitionMeta{}, apperr.New(apperr.CodeCompetitionNotFound, "比赛不存在或已结束")
	}
	if err != nil {
		return nil, competitionMeta{}, apperr.Errorf(apperr.CodeInternal, "查询比赛失败: %v", err)
	}
	groups, err := s.groups.GroupsGetId(ctx, []string{groupID})
	if err != nil {
		return nil, competitionMeta{}, apperr.Errorf(apperr.CodeInternal, "查询比赛群组失败: %v", err)
	}
	if len(groups) == 0 {
		return nil, competitionMeta{}, apperr.New(apperr.CodeCompetitionNotFound, "比赛不存在或已结束")
	}
	group := groups[0]
	meta, ok := parseCompetitionMetadata(group.GetMetadata())
	if !ok {
		return nil, competitionMeta{}, apperr.New(apperr.CodeCompetitionNotFound, "比赛不存在或已结束")
	}
	return group, meta, nil
}

func (s *Competition) resolveActiveGroup(ctx context.Context, code string) (*nakamaapi.Group, competitionMeta, error) {
	group, meta, err := s.resolveGroup(ctx, code)
	if err != nil {
		return nil, competitionMeta{}, err
	}
	if meta.Ended {
		return nil, competitionMeta{}, apperr.New(apperr.CodeCompetitionNotFound, "比赛不存在或已结束")
	}
	return group, meta, nil
}

func (s *Competition) groupUserState(ctx context.Context, groupID, userID string) (int, error) {
	cursor := ""
	for page := 0; page < groupListMaxPages; page++ {
		users, next, err := s.groups.GroupUsersList(ctx, groupID, groupListPageSize, nil, cursor)
		if err != nil {
			return -1, err
		}
		for _, user := range users {
			if user.GetUser().GetId() == userID {
				return groupState(user.GetState()), nil
			}
		}
		if next == "" || next == cursor {
			break
		}
		cursor = next
	}
	return -1, nil
}

func (s *Competition) groupUsers(ctx context.Context, groupID string) ([]*nakamaapi.GroupUserList_GroupUser, error) {
	var users []*nakamaapi.GroupUserList_GroupUser
	cursor := ""
	for page := 0; page < groupListMaxPages; page++ {
		batch, next, err := s.groups.GroupUsersList(ctx, groupID, groupListPageSize, nil, cursor)
		if err != nil {
			return nil, err
		}
		users = append(users, batch...)
		if next == "" || next == cursor {
			break
		}
		cursor = next
	}
	return users, nil
}

func (s *Competition) nicknames(ctx context.Context, userIDs []string) map[string]string {
	out := make(map[string]string, len(userIDs))
	reads := make([]*runtime.StorageRead, 0, len(userIDs))
	seen := make(map[string]bool, len(userIDs))
	for _, id := range userIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		reads = append(reads, &runtime.StorageRead{
			Collection: storageCollectionProfile,
			Key:        storageKeyProfile,
			UserID:     id,
		})
	}
	if len(reads) == 0 {
		return out
	}
	objects, err := s.groups.StorageRead(ctx, reads)
	if err != nil {
		s.warn("load competition nicknames failed: %v", err)
		return out
	}
	for _, object := range objects {
		var profile struct {
			Nickname string `json:"nickname"`
		}
		if json.Unmarshal([]byte(object.GetValue()), &profile) == nil {
			out[object.GetUserId()] = profile.Nickname
		}
	}
	return out
}

func (s *Competition) joinUsername(ctx context.Context, userID string) string {
	if s.profile != nil {
		if profile, _, err := s.profile.Get(ctx, userID); err == nil && profile != nil && profile.Nickname != "" {
			return profile.Nickname
		}
	}
	return userID
}

func (s *Competition) warn(format string, args ...interface{}) {
	if s.logger != nil {
		s.logger.Warn(format, args...)
	}
}

func competitionMetadata(code string, ended bool) map[string]interface{} {
	meta := map[string]interface{}{"kind": competitionMetaKind, "code": code}
	if ended {
		meta["ended"] = true
	}
	return meta
}

func competitionMetadataMap(meta competitionMeta) map[string]interface{} {
	return competitionMetadata(meta.Code, meta.Ended)
}

func parseCompetitionMetadata(raw string) (competitionMeta, bool) {
	if strings.TrimSpace(raw) == "" {
		return competitionMeta{}, false
	}
	var meta competitionMeta
	if err := json.Unmarshal([]byte(raw), &meta); err != nil {
		return competitionMeta{}, false
	}
	if meta.Kind != competitionMetaKind {
		return competitionMeta{}, false
	}
	return meta, true
}

func competitionCode(group *nakamaapi.Group, meta competitionMeta) string {
	if meta.Code != "" {
		return meta.Code
	}
	return group.GetName()
}

func competitionRole(state int) string {
	switch state {
	case groupStateSuperadmin:
		return "owner"
	case groupStateAdmin, groupStateMember:
		return "member"
	default:
		return "applicant"
	}
}

func isActiveGroupState(state int) bool {
	return state == groupStateSuperadmin || state == groupStateAdmin || state == groupStateMember
}

func groupState(value *wrapperspb.Int32Value) int {
	if value == nil {
		return groupStateMember
	}
	return int(value.GetValue())
}

// ClampQueryWindow 把查询时间限制在最近 30 天内，返回实际生效的起止时间。
func ClampQueryWindow(startMs, endMs int64, now time.Time) (time.Time, time.Time, error) {
	end := now
	if endMs > 0 {
		end = time.UnixMilli(endMs)
	}
	if end.After(now) {
		end = now
	}
	earliest := end.Add(-CompetitionQueryWindow)
	start := earliest
	if startMs > 0 {
		start = time.UnixMilli(startMs)
	}
	if start.Before(earliest) {
		start = earliest
	}
	if !start.Before(end) {
		return time.Time{}, time.Time{}, apperr.New(apperr.CodeInvalidArgument, "时间范围无效")
	}
	return start, end, nil
}

func randomCompetitionID() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(competitionIDSpan))
	if err != nil {
		return "", err
	}
	value := int64(competitionIDMin) + n.Int64()
	digits := make([]byte, competitionIDDigits)
	for i := competitionIDDigits - 1; i >= 0; i-- {
		digits[i] = byte('0' + value%10)
		value /= 10
	}
	return string(digits), nil
}
