package main

import (
	"context"
	"net/http"
	"testing"

	"eucli-box/pkg/installsource"
	"eucli-box/pkg/types"
)

// recordingNetwork 记录门控放行后的真实请求地址。
type recordingNetwork struct {
	calls []string
}

func (r *recordingNetwork) Do(_ context.Context, request types.HTTPRequest) (types.HTTPResponse, error) {
	r.calls = append(r.calls, request.URL)
	return types.HTTPResponse{StatusCode: http.StatusOK, Body: []byte("ok")}, nil
}

func TestReleaseFetchDoerRoutesBySource(t *testing.T) {
	network := &recordingNetwork{}
	state := installsource.NewState(installsource.Config{
		Source: installsource.OfficialSource,
		Sources: []installsource.Source{
			{Name: "社区商店", Kind: installsource.SourceKindRemote, IndexURL: "https://store.example.com/store/index.json"},
		},
	}, nil)
	doer := releaseFetchDoer{
		official: boxOfficialHTTPDoer{network: network},
		remote:   newRemoteStoreDoer(network, state),
	}

	officialURLs := []string{
		"https://github.com/eucli-projects/eucli-tool-context7/releases/download/v0.1.0/tool-context7_0.1.0_windows-x64.zip",
		"https://raw.githubusercontent.com/eucli-projects/eucli-box-series-release/main/release-catalog/index.json",
		"https://objects.githubusercontent.com/github-production-release-asset/123456/tool.zip",
		"https://release-assets.githubusercontent.com/github-production-release-asset/123456/tool.zip",
	}
	for _, target := range officialURLs {
		req, _ := http.NewRequest(http.MethodGet, target, nil)
		resp, err := doer.Do(req)
		if err != nil {
			t.Fatalf("official request (%s) error = %v", target, err)
		}
		_ = resp.Body.Close()
	}
	remoteRequest, _ := http.NewRequest(http.MethodGet, "https://store.example.com/store/files/tool.zip", nil)
	remoteResponse, err := doer.Do(remoteRequest)
	if err != nil {
		t.Fatalf("remote request error = %v", err)
	}
	_ = remoteResponse.Body.Close()
	otherRequest, _ := http.NewRequest(http.MethodGet, "https://evil.example.com/tool.zip", nil)
	if otherResponse, err := doer.Do(otherRequest); err == nil {
		_ = otherResponse.Body.Close()
		t.Fatal("unregistered host error = nil")
	}
	if len(network.calls) != len(officialURLs)+1 {
		t.Fatalf("network calls = %#v", network.calls)
	}
}

func TestRemoteStoreDoerRequiresHTTPS(t *testing.T) {
	network := &recordingNetwork{}
	state := installsource.NewState(installsource.Config{
		Source: installsource.OfficialSource,
		Sources: []installsource.Source{
			{Name: "社区商店", Kind: installsource.SourceKindRemote, IndexURL: "https://store.example.com/index.json"},
		},
	}, nil)
	doer := newRemoteStoreDoer(network, state)
	request, _ := http.NewRequest(http.MethodGet, "http://store.example.com/index.json", nil)
	if response, err := doer.Do(request); err == nil {
		_ = response.Body.Close()
		t.Fatal("plain http error = nil")
	}
}
