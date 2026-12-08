//go:build unit

package service

import (
	"context"
	"net/http"
	"testing"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func TestAdminOpenAIAccountServiceTierLifecycle(t *testing.T) {
	ctx := context.Background()
	repo := &longContextBillingRepoStub{}
	svc := &adminServiceImpl{accountRepo: repo}
	input := &CreateAccountInput{
		Name: "tier", Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test"}, SkipDefaultGroupBind: true,
		Extra: map[string]any{openAIServiceTierExtraKey: "default"},
	}
	account, err := svc.CreateAccount(ctx, input)
	require.NoError(t, err)
	require.Equal(t, "default", account.Extra[openAIServiceTierExtraKey])

	id := account.ID
	for _, invalid := range []any{"fast", false, map[string]any{}, nil} {
		_, err = svc.UpdateAccount(ctx, id, &UpdateAccountInput{Extra: map[string]any{openAIServiceTierExtraKey: invalid}})
		require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
		require.Equal(t, "default", repo.account.Extra[openAIServiceTierExtraKey])
	}

	account, err = svc.UpdateAccount(ctx, id, &UpdateAccountInput{Extra: map[string]any{openAIServiceTierExtraKey: "ultrafast"}})
	require.NoError(t, err)
	require.Equal(t, "ultrafast", account.Extra[openAIServiceTierExtraKey])
	account, err = svc.UpdateAccount(ctx, id, &UpdateAccountInput{Extra: map[string]any{}})
	require.NoError(t, err)
	require.NotContains(t, account.Extra, openAIServiceTierExtraKey)
}
