package handlers

import "testing"

func TestBuildResponseMarksMembersFromLocalSeenCache(t *testing.T) {
	response := buildResponse([]MemberList{{
		UserID:   7,
		GroupID:  9,
		Nickname: "未知",
		Card:     "未知",
		Source:   "local_seen_cache",
	}}, nil)
	rows, ok := response["data"].([]map[string]interface{})
	if !ok || len(rows) != 1 {
		t.Fatalf("member response data shape = %#v", response["data"])
	}
	if rows[0]["source"] != "local_seen_cache" {
		t.Fatalf("local fallback source missing: %#v", rows[0])
	}
}

func TestBuildResponseOmitsSourceForLiveMembers(t *testing.T) {
	response := buildResponse([]MemberList{{UserID: 7, GroupID: 9}}, nil)
	rows := response["data"].([]map[string]interface{})
	if _, exists := rows[0]["source"]; exists {
		t.Fatalf("live member response must keep its existing shape: %#v", rows[0])
	}
}
