package adminaccess

import "testing"

func TestUsageRefundPermissionIsExplicitAndIndependent(t *testing.T) {
	routes := []struct{ method, path string }{
		{"GET", "/api/v1/admin/users/:id/usage-refund/preview"},
		{"POST", "/api/v1/admin/users/:id/usage-refund"},
	}

	granted := Policy{GlobalPermissions: []string{"users.usage.refund"}}
	for _, route := range routes {
		if !RouteAllowed(granted, route.method, route.path) {
			t.Errorf("users.usage.refund 应放行 %s %s", route.method, route.path)
		}
	}

	// 余额读写权限不得隐式授予用量返还（返还会读取用量构成并增加余额）。
	balanceOnly := Policy{GlobalPermissions: []string{"users.balance.read", "users.balance.write", "usage.read"}}
	for _, route := range routes {
		if RouteAllowed(balanceOnly, route.method, route.path) {
			t.Errorf("余额/用量权限不应放行 %s %s", route.method, route.path)
		}
	}
	if RouteAllowed(granted, "POST", "/api/v1/admin/users/:id/balance") {
		t.Error("users.usage.refund 不应放行任意余额调整")
	}
	if RouteAllowed(Policy{}, "POST", "/api/v1/admin/users/:id/usage-refund") {
		t.Error("空策略不得放行用量返还")
	}
}
