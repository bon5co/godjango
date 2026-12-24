package view

import (
	"crypto/sha256"
	"embed"
	"fmt"
	"net/http"
	"path"
	"strings"
	"sync"
)

const assetURLPrefix = "/static/godjango/"

// assetHashLength is how many hexadecimal digits of the SHA-256 of an asset
// its address carries.
const assetHashLength = 16

//go:embed assets/*
var assetFiles embed.FS

type embeddedAsset struct {
	content     []byte
	contentType string
	etag        string
	// address is the path that names this content and no other.
	address string
}

// frameworkAssets are the files the framework ships, by name.
var frameworkAssets = sync.OnceValue(func() map[string]embeddedAsset {
	assets := make(map[string]embeddedAsset)
	for _, name := range []string{
		"htmx-2.0.9.min.js",
		"alpine-3.15.12.min.js",
		"godjango.js",
		"godjango.css",
	} {
		content, err := assetFiles.ReadFile("assets/" + name)
		if err != nil {
			panic("godjango view: embedded asset missing: " + name)
		}
		sum := fmt.Sprintf("%x", sha256.Sum256(content))
		contentType := "text/javascript; charset=utf-8"
		if strings.HasSuffix(name, ".css") {
			contentType = "text/css; charset=utf-8"
		}
		assets[name] = embeddedAsset{
			content:     content,
			contentType: contentType,
			etag:        `"` + sum + `"`,
			address:     assetURLPrefix + sum[:assetHashLength] + "/" + name,
		}
	}
	return assets
})

// AssetURL returns the address of a framework asset, with the hash of its
// content in it, or "" when the framework has no asset of that name. The names
// are "godjango.css", "godjango.js", "htmx-2.0.9.min.js" and
// "alpine-3.15.12.min.js". Layout links the assets this way; use it in a head
// of your own.
//
// The address changes with the content, so a browser may keep the answer for
// good.
func AssetURL(name string) string {
	return frameworkAssets()[name].address
}

// Assets serves the framework assets under /static/godjango/. The address
// AssetURL returns is served as immutable. The address without the hash,
// /static/godjango/ followed by the name, serves the same content and has to
// be revalidated each time, because what it serves changes with an upgrade.
func Assets() http.Handler {
	type route struct {
		asset        embeddedAsset
		cacheControl string
	}
	routes := make(map[string]route)
	for name, asset := range frameworkAssets() {
		routes[asset.address] = route{asset, "public, max-age=31536000, immutable"}
		routes[assetURLPrefix+name] = route{asset, "no-cache"}
	}
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet && request.Method != http.MethodHead {
			http.NotFound(response, request)
			return
		}
		if path.Clean(request.URL.Path) != request.URL.Path {
			http.NotFound(response, request)
			return
		}
		found, ok := routes[request.URL.Path]
		if !ok {
			http.NotFound(response, request)
			return
		}
		asset := found.asset
		response.Header().Set("Cache-Control", found.cacheControl)
		response.Header().Set("Content-Type", asset.contentType)
		response.Header().Set("ETag", asset.etag)
		if noneMatchNames(request.Header.Values("If-None-Match"), asset.etag) {
			response.WriteHeader(http.StatusNotModified)
			return
		}
		response.Header().Set("Content-Length", fmt.Sprintf("%d", len(asset.content)))
		if request.Method == http.MethodGet {
			_, _ = response.Write(asset.content)
		}
	})
}

// noneMatchNames reports whether an If-None-Match header names the entity tag:
// in a list, in its weak form, or as "*".
func noneMatchNames(lines []string, etag string) bool {
	for _, line := range lines {
		for _, candidate := range strings.Split(line, ",") {
			candidate = strings.TrimPrefix(strings.TrimSpace(candidate), "W/")
			if candidate == etag || candidate == "*" {
				return true
			}
		}
	}
	return false
}
