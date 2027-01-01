package main

import (
	"slices"
	"testing"
)

func TestVerifiedAccountIsolationsIncludeQwenKimiCline(t *testing.T) {
	cases := []struct {
		agent string
		env   string
		extra map[string]string
		creds []string
	}{
		{agent: "qwen", env: "QWEN_HOME", creds: []string{"OPENAI_API_KEY", "QWEN_TOKEN_PLAN_API_KEY"}},
		{agent: "kimi", env: "KIMI_CODE_HOME", creds: []string{"KIMI_API_KEY", "MOONSHOT_API_KEY"}},
		{agent: "cline", env: "CLINE_DIR", extra: map[string]string{"CLINE_DATA_DIR": "data"}, creds: []string{"OPENROUTER_API_KEY", "CLINE_API_KEY"}},
	}
	for _, tc := range cases {
		iso, ok := verifiedAccountIsolations[tc.agent]
		if !ok {
			t.Fatalf("%s has no account isolation", tc.agent)
		}
		if iso.ConfigEnv != tc.env {
			t.Errorf("%s ConfigEnv = %q, want %q", tc.agent, iso.ConfigEnv, tc.env)
		}
		if isProtectedEnvKey(iso.ConfigEnv) {
			t.Errorf("%s ConfigEnv %q is protected", tc.agent, iso.ConfigEnv)
		}
		if iso.LoginCommand != tc.agent {
			t.Errorf("%s LoginCommand = %q, want %q", tc.agent, iso.LoginCommand, tc.agent)
		}
		if iso.Source == "" || iso.LoginHint == "" {
			t.Errorf("%s must document its source and login hint", tc.agent)
		}
		for env, folder := range tc.extra {
			found := false
			for _, dir := range iso.ExtraDirs {
				if dir.Env == env && dir.Folder == folder {
					found = true
				}
			}
			if !found {
				t.Errorf("%s ExtraDirs = %+v, want %s -> %s", tc.agent, iso.ExtraDirs, env, folder)
			}
		}
		for _, cred := range tc.creds {
			if !slices.Contains(iso.CredentialEnvs, cred) {
				t.Errorf("%s CredentialEnvs missing %q", tc.agent, cred)
			}
		}
		if _, refused := accountRefusals[tc.agent]; refused {
			t.Errorf("%s is still in accountRefusals", tc.agent)
		}
	}
}
