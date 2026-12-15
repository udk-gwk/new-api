package controller

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// udk: agentopia keys run in the user's group with the most models, and "refresh"
// re-applies that (plus all_models) to a key minted earlier.
func TestUdkAgentKeyBestGroup(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Ability{}))
	t.Setenv("OIDC_GROUP_MAPPING", `[{"claim":"GenKI Team","group":"genki"}]`)

	previousGroups := setting.UserUsableGroups2JSONString()
	previousRatios, err := common.Marshal(ratio_setting.GetGroupRatioCopy())
	require.NoError(t, err)
	// "us" may be picked by everyone but has no ratio, "hidden" has a ratio but is not usable
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","eu":"EU","us":"US"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"eu":1,"genki":1,"hidden":1}`))
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(previousGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(string(previousRatios)))
	})

	ability := func(group, m string) model.Ability {
		return model.Ability{Group: group, Model: m, ChannelId: 1, Enabled: true}
	}
	require.NoError(t, db.Create(&[]model.Ability{
		ability("genki", "sovereign-medium"), ability("genki", "sovereign-tts"),
		ability("eu", "sovereign-medium"),
		ability("us", "a"), ability("us", "b"), ability("us", "c"), ability("us", "d"),
		ability("hidden", "a"), ability("hidden", "b"), ability("hidden", "c"), ability("hidden", "d"),
	}).Error)

	provision := func(body map[string]any) map[string]any {
		ctx, rec := newAuthenticatedContext(t, http.MethodPost, "/api/udk/agent-key", body, 1)
		UdkProvisionAgentKey(ctx)
		require.Equal(t, http.StatusOK, rec.Code)
		resp := decodeAPIResponse(t, rec)
		require.True(t, resp.Success, resp.Message)
		var data map[string]any
		require.NoError(t, common.Unmarshal(resp.Data, &data))
		return data
	}
	body := map[string]any{
		"oidc_id": "sub-best", "username": "best", "groups": []string{"GenKI Team"},
		"name": "agentopia", "models": []string{"sovereign-medium"}, "remain_quota": 5000,
	}

	// genki (2 models) beats eu (1); us (4) has no ratio, hidden (4) is not usable: own group
	first := provision(body)
	assert.Equal(t, "genki", first["group"])
	assert.Equal(t, "", first["token_group"])
	assert.Equal(t, false, first["all_models"])

	// a usable group with more models wins once it has them; refresh moves the key there
	require.NoError(t, db.Create(&[]model.Ability{ability("eu", "eu-medium"), ability("eu", "eu-high")}).Error)
	again := provision(body)
	assert.Equal(t, false, again["token_updated"])
	assert.Equal(t, "", again["token_group"])

	body["refresh"] = true
	body["all_models"] = true
	body["models"] = []string{}
	moved := provision(body)
	assert.Equal(t, true, moved["token_updated"])
	assert.Equal(t, "eu", moved["token_group"])
	assert.Equal(t, true, moved["all_models"])
	assert.Equal(t, first["key"], moved["key"])

	var token model.Token
	require.NoError(t, db.Where("name = ?", "agentopia").First(&token).Error)
	assert.Equal(t, "eu", token.Group)
	assert.False(t, token.ModelLimitsEnabled)
	assert.Equal(t, "", token.ModelLimits)
	assert.Equal(t, 5000, token.RemainQuota)
	assert.False(t, token.UnlimitedQuota)

	// unlimited_quota lifts the key's own cap on refresh
	body["unlimited_quota"] = true
	provision(body)
	require.NoError(t, db.Where("name = ?", "agentopia").First(&token).Error)
	assert.True(t, token.UnlimitedQuota)

	// a new key is minted in the best group straight away
	fresh := provision(map[string]any{
		"oidc_id": "sub-new", "groups": []string{"GenKI Team"}, "name": "agentopia", "all_models": true,
		"unlimited_quota": true,
	})
	assert.Equal(t, true, fresh["token_created"])
	assert.Equal(t, "eu", fresh["token_group"])
	assert.Equal(t, true, fresh["all_models"])
	var minted model.Token
	require.NoError(t, db.Where("id = ?", int(fresh["token_id"].(float64))).First(&minted).Error)
	assert.True(t, minted.UnlimitedQuota)
}

// udk: agentopia may name the group a key runs in ("group"). It must be a group with a
// ratio; a new user is created in it, an existing user keeps their own group and the key
// is only moved there when that group may use it. Without "group" nothing changes.
func TestUdkAgentKeyGroup(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Ability{}))
	t.Setenv("OIDC_GROUP_MAPPING", `[{"claim":"GenKI Team","group":"genki"}]`)

	previousGroups := setting.UserUsableGroups2JSONString()
	previousRatios, err := common.Marshal(ratio_setting.GetGroupRatioCopy())
	require.NoError(t, err)
	// everyone may use default and eu; us and genki are assigned by an admin
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","eu":"EU"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"eu":1,"us":1,"genki":1}`))
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(previousGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(string(previousRatios)))
	})
	// eu has the most models, so without "group" a default user's key goes there
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "default", Model: "sovereign-medium", ChannelId: 1, Enabled: true},
		{Group: "eu", Model: "sovereign-medium", ChannelId: 1, Enabled: true},
		{Group: "eu", Model: "eu-medium", ChannelId: 1, Enabled: true},
	}).Error)

	provision := func(body map[string]any) (int, map[string]any, string) {
		ctx, rec := newAuthenticatedContext(t, http.MethodPost, "/api/udk/agent-key", body, 1)
		UdkProvisionAgentKey(ctx)
		resp := decodeAPIResponse(t, rec)
		var data map[string]any
		if resp.Success {
			require.NoError(t, common.Unmarshal(resp.Data, &data))
		}
		return rec.Code, data, resp.Message
	}
	stored := func(oidcID string) (model.User, model.Token) {
		var user model.User
		require.NoError(t, db.Where("oidc_id = ?", oidcID).First(&user).Error)
		var token model.Token
		require.NoError(t, db.Where("user_id = ? AND name = ?", user.Id, "agentopia").First(&token).Error)
		return user, token
	}
	countUsers := func() int64 {
		var n int64
		require.NoError(t, db.Model(&model.User{}).Count(&n).Error)
		return n
	}

	// absent group: today's behaviour (mapped signup group, best group for the key)
	code, plain, _ := provision(map[string]any{
		"oidc_id": "sub-plain", "name": "agentopia", "models": []string{"sovereign-medium"}, "remain_quota": 5000,
	})
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "default", plain["group"])
	assert.Equal(t, "eu", plain["token_group"])
	// an empty or blank group is the same as no group
	code, blank, _ := provision(map[string]any{
		"oidc_id": "sub-plain", "name": "agentopia", "models": []string{"sovereign-medium"}, "group": "  ",
	})
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, false, blank["token_updated"])
	assert.Equal(t, "eu", blank["token_group"])

	// a new user is created in the named group (over the mapped one); the key runs there
	code, created, _ := provision(map[string]any{
		"oidc_id": "sub-us", "username": "usa", "groups": []string{"GenKI Team"},
		"name": "agentopia", "all_models": true, "group": "us",
	})
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, true, created["user_created"])
	assert.Equal(t, true, created["token_created"])
	assert.Equal(t, "us", created["group"])
	assert.Equal(t, "us", created["token_group"])
	user, token := stored("sub-us")
	assert.Equal(t, "us", user.Group)
	assert.Equal(t, "us", token.Group)

	// unknown groups are refused with 400 and create nothing
	before := countUsers()
	for _, group := range []string{"nope", "auto", "Default"} {
		code, _, message := provision(map[string]any{
			"oidc_id": "sub-unknown", "name": "agentopia", "models": []string{"sovereign-medium"}, "group": group,
		})
		assert.Equal(t, http.StatusBadRequest, code, group)
		assert.Contains(t, message, "unknown group", group)
	}
	assert.Equal(t, before, countUsers())

	// an existing user keeps their own group; their key moves to the named group
	// (no refresh needed), keeps its key, quota and model list
	code, moved, _ := provision(map[string]any{
		"oidc_id": "sub-plain", "name": "agentopia", "models": []string{"other"}, "group": "default",
	})
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, true, moved["token_updated"])
	assert.Equal(t, false, moved["user_created"])
	assert.Equal(t, "default", moved["group"])
	assert.Equal(t, "default", moved["token_group"])
	assert.Equal(t, plain["key"], moved["key"])
	user, token = stored("sub-plain")
	assert.Equal(t, "default", user.Group)
	assert.Equal(t, "default", token.Group)
	assert.Equal(t, "sovereign-medium", token.ModelLimits)
	assert.Equal(t, 5000, token.RemainQuota)

	// the same group again changes nothing
	code, same, _ := provision(map[string]any{
		"oidc_id": "sub-plain", "name": "agentopia", "models": []string{"sovereign-medium"}, "group": "default",
	})
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, false, same["token_updated"])

	// a group the user's own group may not use would give a key the relay refuses: 400,
	// key and user unchanged
	code, _, message := provision(map[string]any{
		"oidc_id": "sub-plain", "name": "agentopia", "models": []string{"sovereign-medium"}, "group": "genki",
	})
	assert.Equal(t, http.StatusBadRequest, code)
	assert.Contains(t, message, "not usable")
	user, token = stored("sub-plain")
	assert.Equal(t, "default", user.Group)
	assert.Equal(t, "default", token.Group)

	// refresh with a group re-applies the model rule in that group
	code, refreshed, _ := provision(map[string]any{
		"oidc_id": "sub-plain", "name": "agentopia", "all_models": true, "refresh": true, "group": "eu",
	})
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, true, refreshed["token_updated"])
	assert.Equal(t, "eu", refreshed["token_group"])
	assert.Equal(t, true, refreshed["all_models"])
	assert.Equal(t, plain["key"], refreshed["key"])
	user, token = stored("sub-plain")
	assert.Equal(t, "default", user.Group)
	assert.Equal(t, "eu", token.Group)
	assert.False(t, token.ModelLimitsEnabled)
}
