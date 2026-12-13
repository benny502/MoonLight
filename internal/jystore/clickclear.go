package jystore

// ClearClicks 清空点击映射（返回删除条数）。
//
// 映射现在分师傅/事件两张表，两张都要清。
func (s *Store) ClearClicks() (int, error) {
	total := 0
	for _, table := range []string{"npc_master_click", "npc_event_click"} {
		res, err := s.db.Exec(`DELETE FROM ` + table)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += int(n)
	}
	return total, nil
}
