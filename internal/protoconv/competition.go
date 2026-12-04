package protoconv

import (
	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/pkg/database"
)

// CompetitionSummaryToProto 把比赛摘要转换为协议。
func CompetitionSummaryToProto(item database.CompetitionSummary) *daerapi.CompetitionSummary {
	return &daerapi.CompetitionSummary{
		CompetitionId: item.CompetitionID,
		OwnerId:       item.OwnerID,
		CreatedAt:     item.CreatedAt.Unix(),
		MyRole:        item.MyRole,
		MemberCount:   int32(item.MemberCount),
		PendingCount:  int32(item.PendingCount),
	}
}

// CompetitionMembersToProto 批量把比赛成员转换为协议。
func CompetitionMembersToProto(members []database.CompetitionMember) []*daerapi.CompetitionMember {
	out := make([]*daerapi.CompetitionMember, 0, len(members))
	for _, member := range members {
		var joinedAt int64
		if member.JoinedAt != nil {
			joinedAt = member.JoinedAt.Unix()
		}
		out = append(out, &daerapi.CompetitionMember{
			UserId:   member.UserID,
			Nickname: member.Nickname,
			Status:   member.Status,
			JoinedAt: joinedAt,
		})
	}
	return out
}
