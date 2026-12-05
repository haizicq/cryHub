package relay

import "testing"

// TestIPLimiterAcquireRelease 验证每 IP 计数与释放语义（docs/03 §9：20/IP）。
func TestIPLimiterAcquireRelease(t *testing.T) {
	l := newIPLimiter(2)

	if ok, inUse, keys := l.acquire("1.2.3.4"); !ok || inUse != 1 || keys != 1 {
		t.Fatalf("first acquire: ok=%v inUse=%d keys=%d", ok, inUse, keys)
	}
	if ok, inUse, _ := l.acquire("1.2.3.4"); !ok || inUse != 2 {
		t.Fatalf("second acquire: ok=%v inUse=%d", ok, inUse)
	}
	if ok, inUse, _ := l.acquire("1.2.3.4"); ok || inUse != 2 {
		t.Fatalf("third acquire must be rejected, inUse=%d", inUse)
	}
	// 其他源地址不受影响
	if ok, _, keys := l.acquire("5.6.7.8"); !ok || keys != 2 {
		t.Fatalf("other ip acquire: ok=%v keys=%d", ok, keys)
	}

	// 释放一个额度后可再用
	if inUse, _ := l.release("1.2.3.4"); inUse != 1 {
		t.Fatalf("after release inUse = %d, want 1", inUse)
	}
	if ok, inUse, _ := l.acquire("1.2.3.4"); !ok || inUse != 2 {
		t.Fatalf("reacquire: ok=%v inUse=%d", ok, inUse)
	}

	// 释放未记录的 key 不得为负
	if inUse, keys := l.release("9.9.9.9"); inUse != 0 || keys != 2 {
		t.Fatalf("release unknown: inUse=%d keys=%d", inUse, keys)
	}

	if total, keys := l.usage(); total != 3 || keys != 2 {
		t.Fatalf("usage = (%d,%d), want (3,2)", total, keys)
	}
}

// TestIPLimiterUnlimited 验证 limit<=0 表示不限。
func TestIPLimiterUnlimited(t *testing.T) {
	l := newIPLimiter(0)
	for i := 0; i < 100; i++ {
		if ok, _, _ := l.acquire("10.0.0.1"); !ok {
			t.Fatalf("unlimited limiter rejected connection %d", i+1)
		}
	}
}
