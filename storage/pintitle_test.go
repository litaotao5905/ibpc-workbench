package storage

import "testing"

func TestConvPinsAndTitles(t *testing.T) {
	store, dir := newSeededStore(t)
	convs := store.GetAllConversations()
	if len(convs) < 2 {
		t.Skip("种子数据会话不足")
	}
	a, b := convs[0].ID, convs[1].ID

	// 置顶：每人独立，按置顶时间；重复置顶不改时间
	if err := store.SetConvPin("ou_a", a, true); err != nil {
		t.Fatal(err)
	}
	t1 := store.GetConvPins("ou_a")[a]
	if t1 == 0 {
		t.Fatal("应记录置顶时间")
	}
	_ = store.SetConvPin("ou_a", a, true)
	if store.GetConvPins("ou_a")[a] != t1 {
		t.Fatal("重复置顶不应改变时间")
	}
	_ = store.SetConvPin("ou_a", b, true)
	if len(store.GetConvPins("ou_a")) != 2 || len(store.GetConvPins("ou_b")) != 0 {
		t.Fatal("多个置顶 / 每人独立不对")
	}
	if err := store.SetConvPin("ou_a", "conv_nope", true); err == nil {
		t.Fatal("不存在的会话应报错")
	}
	_ = store.SetConvPin("ou_a", a, false)
	if _, ok := store.GetConvPins("ou_a")[a]; ok {
		t.Fatal("取消置顶失败")
	}

	// 自定义标题：映射在视图里出现；空串清除
	if err := store.SetConvTitle(a, "我的标题"); err != nil {
		t.Fatal(err)
	}
	find := func(id string) string {
		for _, c := range store.GetAllConversations() {
			if c.ID == id {
				return c.CustomTitle
			}
		}
		return "?"
	}
	if find(a) != "我的标题" || find(b) != "" {
		t.Fatalf("自定义标题映射不对: %q / %q", find(a), find(b))
	}

	// 落盘后重新加载仍在
	_ = store.SetConvPin("ou_a", a, true)
	again, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if again.GetConvPins("ou_a")[a] == 0 {
		t.Fatal("置顶未持久化")
	}
	for _, c := range again.GetAllConversations() {
		if c.ID == a && c.CustomTitle != "我的标题" {
			t.Fatal("标题未持久化")
		}
	}
	_ = store.SetConvTitle(a, "")
	if find(a) != "" {
		t.Fatal("清除自定义标题失败")
	}

	// 云盘缓存文件夹
	_ = store.SetDriveCacheFolder("ou_a", "fld1")
	if store.GetDriveCacheFolder("ou_a") != "fld1" || store.GetDriveCacheFolder("ou_b") != "" {
		t.Fatal("云盘缓存文件夹映射不对")
	}
}
