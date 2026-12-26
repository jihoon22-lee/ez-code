package ade

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Older browsers read this JSON, so these pin every key of a Provider's row:
// which appear, which vanish and which are null.
func TestProviderViewJSON(t *testing.T) {
	t.Setenv("EZ_CODE_INSTANCE_ROOT", "/pin/root")
	t.Setenv("EZ_CODE_TEST_MODEL_CONTROL", "")
	yes, no := true, false
	served := func() *atomic.Int32 { v := &atomic.Int32{}; v.Store(1); return v }

	full := &Provider{
		Config: Config{ID: "full", Name: "Full", Version: "9.9.9", Protocol: "v2", Management: "external",
			Executable: "/pin/bin", Profile: "/pin/profile", PluginPolicy: "none", StartupPolicy: "manual",
			Env: map[string]string{"A": "b"}, SessionPath: "/pin/sessions", AllowEnv: []string{"A"},
			NativeConfig: "/pin/profile/config/opencode.json", InheritPath: &no, EnableProjectConfig: &yes,
			TreatAs: "2.2.5", storageScope: "scope"},
		agentFiles: map[string]agentMedia{"build": {Image: true}}, treatedAs: "2.2.5",
		comparison:     &schemaComparison{Pin: "2.2.5", Missing: []string{"route"}, Problem: "why"},
		manageSessions: true, jobSupport: served(), contextUsage: served(),
		catalog: &atomic.Pointer[nativeCatalog]{}, pid: 42, epoch: "e1",
	}
	full.catalog.Store(&nativeCatalog{defaultModel: "p/m", models: []string{"p/m"}, agents: []string{"build"},
		variants: map[string][]string{"p/m": {"high"}},
		speeds:   map[string]nativeModelSpeed{"p/m": {Base: "p/m", ID: "p/m-fast", Faster: true}}})

	const readOnlyReason = "공식 배포 파일로 확인한 OpenCode이거나 설정에서 보안 경계 적용 신뢰를 켠 경우에만 사용할 수 있습니다."
	const mediaReasons = `"audioGeneration":"이 OpenCode 버전에서는 음성 생성 API가 확인되지 않았습니다.","automations":"이 OpenCode 버전에서는 네이티브 자동화 API가 확인되지 않았습니다.",`
	const sessionAssetReason = `"sessionAssets":"이 OpenCode 버전에서는 세션 미디어 자산 API가 확인되지 않았습니다.",`

	for _, c := range []struct {
		name    string
		p       *Provider
		control *providerControl
		want    string
	}{
		{name: "everything set", p: full, control: &providerControl{config: Config{TreatAs: "2.2.5",
			Env: map[string]string{"A": "b"}, Executable: "/pin/bin"}, lifecycle: "running", problem: "boom", lastSeen: 7,
			restartTimes: []time.Time{time.Now()}, nextRestart: time.UnixMilli(1234)}, want: `{"agentFiles":{"build":{"image":true,"audio":false}},"agents":["build"],"allowEnv":["A"],"capabilities":{"audioGeneration":false,"automations":false,"modelSelection":true,"modeSelection":true,"thinkingSelection":true,"steering":true,"sessionFork":true,"sessionDelete":true,"backgroundTools":true,"compaction":true,"contextUsage":true,"jobCancellation":true,"jobs":true,"manageSessions":true,"modelSpeed":true,"nativeFirstToken":true,"nativeInputs":true,"projectScope":"unverified","readOnlyGitReview":false,"reasons":{` + mediaReasons + `"projectScope":"Provider가 실행 중일 때 확인합니다.","readOnlyGitReview":"` + readOnlyReason + `",` + sessionAssetReason + `"todoTool":"꺼져 있어 세션의 진행 단계가 보이지 않습니다."},"sessionAssets":false,"todoTool":false,"todoToolFixed":false,"verifiedDistribution":false},"catalogState":"ready","configDirectory":"/pin/profile/config","configRegistry":"$ROOT/providers.json","configTrustCarrier":false,"defaultModel":"p/m","demoProfile":false,"distribution":{"applied":"2.2.5","compared":"2.2.5","missing":["route"],"pinned":false,"pins":$PINS,"problem":"why","treatAs":"2.2.5","verified":false},"enableProjectConfig":true,"env":{"A":"b"},"epoch":"e1","error":"boom","executable":"/pin/bin","health":{"process":false,"api":false,"stream":false},"id":"full","inheritPath":false,"lastSeen":7,"lifecycle":"running","management":"external","modelSpeeds":{"p/m":{"base":"p/m","id":"p/m-fast","faster":true}},"models":["p/m"],"name":"Full","nativeConfig":"/pin/profile/config/opencode.json","nativeConfigFile":"opencode.json","nextRestartAt":1234,"pid":42,"pluginPolicy":"none","profile":"/pin/profile","protocol":"v2","restarts":1,"sessionPath":"/pin/sessions","startupPolicy":"manual","storageScope":"scope","todoTool":false,"variants":{"p/m":["high"]},"version":"9.9.9"}`},
		{name: "zero values with a control", p: &Provider{Config: Config{ID: "bare"}, comparison: &schemaComparison{}},
			control: &providerControl{}, want: `{"agentFiles":null,"agents":[],"allowEnv":null,"capabilities":{"audioGeneration":false,"automations":false,"modelSelection":false,"modeSelection":false,"thinkingSelection":false,"steering":true,"sessionFork":false,"sessionDelete":false,"backgroundTools":false,"compaction":false,"contextUsage":false,"jobCancellation":false,"jobs":false,"manageSessions":false,"modelSpeed":false,"nativeFirstToken":false,"nativeInputs":false,"projectScope":"unverified","readOnlyGitReview":false,"reasons":{` + mediaReasons + `"backgroundTools":"OpenCode V2 서버가 준비되면 활성화됩니다.","compaction":"OpenCode V2 서버가 준비되면 활성화됩니다.","contextUsage":"세션의 컨텍스트 사용량을 처음 읽으면 확인됩니다.","jobCancellation":"이 OpenCode 버전에서는 백그라운드 Job API가 확인되지 않았습니다.","jobs":"이 OpenCode 버전에서는 백그라운드 Job API가 확인되지 않았습니다.","manageSessions":"OpenCode V2 서버가 준비되면 활성화됩니다.","modelSpeed":"속도 메타데이터를 보고한 모델이 없습니다.","projectScope":"Provider가 실행 중일 때 확인합니다.","readOnlyGitReview":"` + readOnlyReason + `","sessionAssets":"이 OpenCode 버전에서는 세션 미디어 자산 API가 확인되지 않았습니다."},"sessionAssets":false,"todoTool":false,"todoToolFixed":false,"verifiedDistribution":false},"catalogState":"unavailable","configTrustCarrier":false,"defaultModel":"","demoProfile":true,"distribution":{"applied":"","compared":"","missing":[],"pinned":false,"pins":$PINS,"problem":"","treatAs":"","verified":false},"enableProjectConfig":true,"env":null,"epoch":"","error":"","executable":"","health":{"process":false,"api":false,"stream":false},"id":"bare","inheritPath":true,"lastSeen":0,"lifecycle":"","management":"","modelSpeeds":null,"models":[],"name":"","nativeConfig":"","pid":0,"pluginPolicy":"","profile":"","protocol":"","sessionPath":"$STORAGE","startupPolicy":"","storageScope":"","todoTool":false,"variants":null,"version":""}`},
		{name: "no control", p: &Provider{Config: Config{ID: "bare"}}, want: `{"agentFiles":null,"agents":[],"allowEnv":null,"capabilities":{"audioGeneration":false,"automations":false,"modelSelection":false,"modeSelection":false,"thinkingSelection":false,"steering":true,"sessionFork":false,"sessionDelete":false,"backgroundTools":false,"compaction":false,"contextUsage":false,"jobCancellation":false,"jobs":false,"manageSessions":false,"modelSpeed":false,"nativeFirstToken":false,"nativeInputs":false,"projectScope":"unverified","readOnlyGitReview":false,"reasons":{` + mediaReasons + `"backgroundTools":"OpenCode V2 서버가 준비되면 활성화됩니다.","compaction":"OpenCode V2 서버가 준비되면 활성화됩니다.","contextUsage":"세션의 컨텍스트 사용량을 처음 읽으면 확인됩니다.","jobCancellation":"이 OpenCode 버전에서는 백그라운드 Job API가 확인되지 않았습니다.","jobs":"이 OpenCode 버전에서는 백그라운드 Job API가 확인되지 않았습니다.","manageSessions":"OpenCode V2 서버가 준비되면 활성화됩니다.","modelSpeed":"속도 메타데이터를 보고한 모델이 없습니다.","projectScope":"Provider가 실행 중일 때 확인합니다.","readOnlyGitReview":"` + readOnlyReason + `","sessionAssets":"이 OpenCode 버전에서는 세션 미디어 자산 API가 확인되지 않았습니다."},"sessionAssets":false,"todoTool":false,"todoToolFixed":false,"verifiedDistribution":false},"configTrustCarrier":false,"defaultModel":"","demoProfile":true,"distribution":{"applied":"","pinned":false,"pins":$PINS,"treatAs":"","verified":false},"enableProjectConfig":true,"env":null,"epoch":"","executable":"","health":{"process":false,"api":false,"stream":false},"id":"bare","inheritPath":true,"management":"","modelSpeeds":null,"models":[],"name":"","nativeConfig":"","pid":0,"pluginPolicy":"","profile":"","protocol":"","sessionPath":"$STORAGE","startupPolicy":"","storageScope":"","todoTool":false,"variants":null,"version":""}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newState()
			s.providers[c.p.ID] = c.p
			if c.control != nil {
				s.controls = map[string]*providerControl{c.p.ID: c.control}
			}
			data, err := json.Marshal(s.providerViews())
			if err != nil {
				t.Fatal(err)
			}
			var got, want []map[string]any
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 {
				t.Fatalf("got %d rows", len(got))
			}
			// Pin the additive compatibility envelope separately before exact comparison
			// of all existing wire fields.
			compatObj, ok := got[0]["compatibility"].(map[string]any)
			if !ok || compatObj["tier"] == "" || compatObj["features"] == nil {
				t.Fatalf("compatibility missing or malformed: %#v", got[0]["compatibility"])
			}
			delete(got[0], "compatibility")
			// What depends on the instance root and on the pinned versions.
			pins, _ := json.Marshal(nativePinVersions())
			expected := strings.NewReplacer("$ROOT", filepath.ToSlash(Root()), "$STORAGE", sessionStorage(c.p.Config), "$PINS", string(pins)).Replace(c.want)
			if err := json.Unmarshal([]byte("["+expected+"]"), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("JSON changed:\n got %s\nwant [%s]", data, expected)
			}
		})
	}
}
