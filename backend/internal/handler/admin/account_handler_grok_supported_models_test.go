package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type grokSupportedModelsPayload struct {
	Code int `json:"code"`
	Data struct {
		Models    []string `json:"models"`
		Source    string   `json:"source"`
		FetchedAt string   `json:"fetched_at"`
		ExpiresAt string   `json:"expires_at"`
	} `json:"data"`
}

func newGrokSupportedModelsRouter(adminSvc service.AdminService, upstream *grokDiagHandlerUpstream) *gin.Engine {
	handler := NewAccountHandler(adminSvc, nil, nil, nil, nil, nil, nil, nil, newGrokDiagTestService(nil, upstream), nil, nil, nil, nil, nil)
	router := gin.New()
	router.GET("/api/v1/admin/accounts/grok/supported-models", handler.GetGrokSupportedModels)
	return router
}

func serveGrokSupportedModels(t *testing.T, router *gin.Engine, query string) (*httptest.ResponseRecorder, grokSupportedModelsPayload) {
	t.Helper()
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/grok/supported-models"+query, nil))
	var payload grokSupportedModelsPayload
	if rec.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload), rec.Body.String())
	}
	return rec, payload
}

func TestAccountHandlerGrokSupportedModelsWithoutAccountUsesBuiltinCatalog(t *testing.T) {
	gin.SetMode(gin.TestMode)
	upstream := &grokDiagHandlerUpstream{}
	router := newGrokSupportedModelsRouter(newStubAdminService(), upstream)

	rec, payload := serveGrokSupportedModels(t, router, "")

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, service.GrokSupportedModelsSourceBuiltin, payload.Data.Source)
	require.ElementsMatch(t, xai.DefaultModelIDs(), payload.Data.Models)
	require.NotContains(t, payload.Data.Models, "grok-latest")
	require.Empty(t, payload.Data.FetchedAt)
	require.Zero(t, upstream.calls)
}

func TestAccountHandlerGrokSupportedModelsUsesFreshAccountSnapshot(t *testing.T) {
	gin.SetMode(gin.TestMode)
	upstream := &grokDiagHandlerUpstream{}
	account := grokDiagDetailAccount(t)
	account.Credentials["access_token"] = "access-secret"
	router := newGrokSupportedModelsRouter(&simpleModeAccountService{stubAdminService: newStubAdminService(), account: account}, upstream)

	rec, payload := serveGrokSupportedModels(t, router, "?account_id=25")

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, service.GrokSupportedModelsSourceUpstream, payload.Data.Source)
	require.Equal(t, "grok-4.7", payload.Data.Models[0])
	require.NotContains(t, payload.Data.Models, "grok-4.6")
	require.Contains(t, payload.Data.Models, xai.DefaultImagineImageQualityModel)
	require.NotEmpty(t, payload.Data.FetchedAt)
	require.NotEmpty(t, payload.Data.ExpiresAt)
	require.NotContains(t, rec.Body.String(), "access-secret")
	require.Zero(t, upstream.calls)
}

func TestAccountHandlerGrokSupportedModelsFallsBackWithoutSnapshot(t *testing.T) {
	gin.SetMode(gin.TestMode)
	account := service.Account{
		ID: 25, Name: "grok", Platform: service.PlatformGrok, Type: service.AccountTypeOAuth, Status: service.StatusActive,
		Credentials: map[string]any{"access_token": "access-secret"},
	}
	router := newGrokSupportedModelsRouter(&simpleModeAccountService{stubAdminService: newStubAdminService(), account: account}, &grokDiagHandlerUpstream{})

	rec, payload := serveGrokSupportedModels(t, router, "?account_id=25")

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, service.GrokSupportedModelsSourceBuiltin, payload.Data.Source)
	require.ElementsMatch(t, xai.DefaultModelIDs(), payload.Data.Models)
}

func TestAccountHandlerGrokSupportedModelsRejectsInvalidAccounts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	nonGrok := service.Account{ID: 3, Name: "claude", Platform: service.PlatformAnthropic, Type: service.AccountTypeOAuth, Status: service.StatusActive}
	router := newGrokSupportedModelsRouter(&simpleModeAccountService{stubAdminService: newStubAdminService(), account: nonGrok}, &grokDiagHandlerUpstream{})

	rec, _ := serveGrokSupportedModels(t, router, "?account_id=abc")
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())

	rec, _ = serveGrokSupportedModels(t, router, "?account_id=0")
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())

	rec, _ = serveGrokSupportedModels(t, router, "?account_id=3")
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "not a Grok account")
}
