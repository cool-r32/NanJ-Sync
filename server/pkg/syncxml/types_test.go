package syncxml

import (
	"encoding/xml"
	"testing"
)

func TestUnmarshalXMLEntitiesAndRTPTSemantics(t *testing.T) {
	input := `<sync2ch_request sync_number="12" client_id="345" sync_rl="1" client_name="ChMate" client_version="0.8" os="Android">
		<thread_group category="favorite">
			<dir name="★" id_list="1,2,3" />
		</thread_group>
		<entities>
			<th id="1" url="https://egg.5ch.net/test/read.cgi/livejupiter/1/" title="T1" read="10" now="11" count="20" rt="0" pt="42" />
			<th id="2" url="https://egg.5ch.net/test/read.cgi/livejupiter/2/" title="T2" read="5" now="5" count="5" />
		</entities>
	</sync2ch_request>`

	var req Request
	if err := xml.Unmarshal([]byte(input), &req); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if req.SyncNumber != 12 || req.ClientID != 345 || req.ClientName != "ChMate" || req.ClientVer != "0.8" || req.OS != "Android" {
		t.Fatalf("unexpected header: sync=%d client=%d name=%q ver=%q os=%q", req.SyncNumber, req.ClientID, req.ClientName, req.ClientVer, req.OS)
	}
	if !req.HasEntities || !req.HasThreadGroup {
		t.Fatalf("HasEntities=%v HasThreadGroup=%v, want true/true", req.HasEntities, req.HasThreadGroup)
	}
	if len(req.Entities.Threads) != 2 {
		t.Fatalf("len(Entities.Threads) = %d, want 2", len(req.Entities.Threads))
	}
	t1, t2 := req.Entities.Threads[0], req.Entities.Threads[1]
	if t1.RT == nil || *t1.RT != 0 {
		t.Errorf("t1.RT = %v, want pointer to 0", t1.RT)
	}
	if t1.PT == nil || *t1.PT != 42 {
		t.Errorf("t1.PT = %v, want pointer to 42", t1.PT)
	}
	if t2.RT != nil || t2.PT != nil {
		t.Errorf("t2.RT=%v t2.PT=%v, want nil/nil", t2.RT, t2.PT)
	}
}

func TestUnmarshalXMLLegacyThreadGroupAndNestedDirs(t *testing.T) {
	input := `<sync2ch_request sync_number="3" client_id="9">
		<thread_group category="label">
			<dir name="LabelDir">
				<thread url="https://egg.5ch.net/test/read.cgi/livejupiter/999/" title="IgnoreMe" />
			</dir>
		</thread_group>
		<thread_group category="favorite">
			<thread url="https://egg.5ch.net/test/read.cgi/livejupiter/1/" title="Root" />
			<thread url="   " title="EmptyURL" />
			<dir name="Outer">
				<th url="https://egg.5ch.net/test/read.cgi/livejupiter/2/" title="InOuter" />
				<dir name="Inner">
					<thread id="custom" url="https://egg.5ch.net/test/read.cgi/livejupiter/3/" title="InInner" />
				</dir>
			</dir>
		</thread_group>
	</sync2ch_request>`

	var req Request
	if err := xml.Unmarshal([]byte(input), &req); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if req.HasEntities {
		t.Fatalf("HasEntities should be false for legacy thread_group payload")
	}
	if !req.HasThreadGroup {
		t.Fatalf("HasThreadGroup should be true")
	}
	if len(req.Entities.Threads) != 3 {
		t.Fatalf("len(Entities.Threads) = %d, want 3 (empty URL skipped)", len(req.Entities.Threads))
	}
	if req.Entities.Threads[0].ID != "0" || req.Entities.Threads[1].ID != "1" || req.Entities.Threads[2].ID != "custom" {
		t.Errorf("unexpected synthesized IDs: %+v", req.Entities.Threads)
	}
	if len(req.ThreadGroup.Dirs) != 3 {
		t.Fatalf("len(Dirs) = %d, want 3", len(req.ThreadGroup.Dirs))
	}
	if req.ThreadGroup.Dirs[0].Name != "" || req.ThreadGroup.Dirs[0].IDList != "0" {
		t.Errorf("dir[0] = %+v", req.ThreadGroup.Dirs[0])
	}
	if req.ThreadGroup.Dirs[1].Name != "Outer" || req.ThreadGroup.Dirs[1].IDList != "1" {
		t.Errorf("dir[1] = %+v", req.ThreadGroup.Dirs[1])
	}
	if req.ThreadGroup.Dirs[2].Name != "Inner" || req.ThreadGroup.Dirs[2].IDList != "custom" {
		t.Errorf("dir[2] = %+v", req.ThreadGroup.Dirs[2])
	}
}

func TestSelectFavoriteGroupFallbackRules(t *testing.T) {
	// category="label" や "history" のみのときは採用しない。
	nonFav := []RequestGroup{
		{Category: "label", Dirs: []RequestDir{{Name: "L"}}},
		{Category: "history", Dirs: []RequestDir{{Name: "H"}}},
	}
	if got := selectFavoriteGroup(nonFav); got.Category != "" || len(got.Dirs) != 0 {
		t.Errorf("expected empty group, got %+v", got)
	}

	// category 未指定のグループはフォールバック対象。
	withEmpty := append(nonFav, RequestGroup{Category: "", Dirs: []RequestDir{{Name: "Fallback"}}})
	if got := selectFavoriteGroup(withEmpty); len(got.Dirs) != 1 || got.Dirs[0].Name != "Fallback" {
		t.Errorf("expected Fallback group, got %+v", got)
	}

	// favorite が最優先（大文字小文字・前後空白無視）。
	withFav := append(withEmpty, RequestGroup{Category: " Favorite ", Dirs: []RequestDir{{Name: "Real"}}})
	if got := selectFavoriteGroup(withFav); len(got.Dirs) != 1 || got.Dirs[0].Name != "Real" {
		t.Errorf("expected Real favorite group, got %+v", got)
	}
}
