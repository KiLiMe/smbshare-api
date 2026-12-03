package share

import "testing"

// TestStatusSince 锁住「增量读日志」的游标语义：界面和 cmd/smbd 都靠它，
// 算错一次就会漏打或多打日志行。
func TestStatusSince(t *testing.T) {
	// 缓冲里只剩 Seq 3、4（1、2 已被裁掉）。
	st := Status{Lines: []Line{{Seq: 3, Text: "c"}, {Seq: 4, Text: "d"}}, LastSeq: 4}

	for _, tc := range []struct {
		seen    uint64
		want    []string
		dropped int
	}{
		{0, []string{"c", "d"}, 2}, // 从头读：前面 2 行已经裁掉了
		{1, []string{"c", "d"}, 1},
		{2, []string{"c", "d"}, 0}, // 从缓冲第一条之前读，一行不少
		{3, []string{"d"}, 0},
		{4, nil, 0}, // 读到末尾
	} {
		lines, dropped := st.Since(tc.seen)
		if dropped != tc.dropped {
			t.Errorf("Since(%d) 裁掉 %d 行，想要 %d", tc.seen, dropped, tc.dropped)
		}
		if len(lines) != len(tc.want) {
			t.Errorf("Since(%d) 给了 %d 行，想要 %d 行", tc.seen, len(lines), len(tc.want))
			continue
		}
		for i, want := range tc.want {
			if lines[i].Text != want {
				t.Errorf("Since(%d) 第 %d 行 = %q，想要 %q", tc.seen, i, lines[i].Text, want)
			}
		}
	}
}
