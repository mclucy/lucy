package curseforge

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"

	"github.com/mclucy/lucy/catalog"
)

const (
	minecraftGameId = 432
	modsClassId     = 6
	modpacksClassId = 4471
)

// curseForgeLoaderTypes maps a lucy ecosystem to the CurseForge ModLoaderType
// enum. An ecosystem absent from the table searches every loader.
// https://docs.curseforge.com/rest-api/#search-mods
var curseForgeLoaderTypes = map[catalog.Ecosystem]int{
	catalog.EcosystemForge:    1,
	catalog.EcosystemFabric:   4,
	catalog.EcosystemQuilt:    5,
	catalog.EcosystemNeoForge: 6,
}

// curseForgeEcosystemsByLoader is the inverse of curseForgeLoaderTypes.
var curseForgeEcosystemsByLoader = func() map[int32]catalog.Ecosystem {
	byLoader := make(map[int32]catalog.Ecosystem, len(curseForgeLoaderTypes))
	for ecosystem, loader := range curseForgeLoaderTypes {
		byLoader[int32(loader)] = ecosystem
	}
	return byLoader
}()

// modLoaderType maps a lucy ecosystem to its CurseForge ModLoaderType enum.
func modLoaderType(p catalog.Ecosystem) int {
	return curseForgeLoaderTypes[p]
}

// modLoaderTypes lists the loader filters that serve a runtime of p, in
// descriptor precedence order. The REST filter takes one value per request, so
// callers union the results.
func modLoaderTypes(p catalog.Ecosystem) []int {
	loaders := p.Loads()
	if len(loaders) == 0 {
		return []int{0}
	}
	types := make([]int, 0, len(loaders))
	for _, loader := range loaders {
		loaderType := modLoaderType(loader)
		if !slices.Contains(types, loaderType) {
			types = append(types, loaderType)
		}
	}
	return types
}

// searchUrlForLoader builds a project search constrained to one loader type. A
// zero loader type searches every loader.
func searchUrlForLoader(query catalog.Name, loader int) string {
	params := url.Values{}
	params.Set("gameId", strconv.Itoa(minecraftGameId))
	params.Set("classId", strconv.Itoa(modsClassId))
	params.Set("searchFilter", string(query))
	// sortField=2 maps to Popularity, and desc is its required direction.
	params.Set("sortField", "2")
	params.Set("sortOrder", "desc")
	params.Set("pageSize", "50")
	if loader != 0 {
		params.Set("modLoaderType", strconv.Itoa(loader))
	}
	return baseUrl + "/v1/mods/search?" + params.Encode()
}

// slugSearchUrlForClass builds a slug lookup constrained to one project class.
func slugSearchUrlForClass(slug catalog.Name, classId int) string {
	params := url.Values{}
	params.Set("gameId", strconv.Itoa(minecraftGameId))
	params.Set("classId", strconv.Itoa(classId))
	params.Set("slug", string(slug))
	params.Set("pageSize", "50")
	return baseUrl + "/v1/mods/search?" + params.Encode()
}

func modUrl(modId int32) string {
	return fmt.Sprintf("%s/v1/mods/%d", baseUrl, modId)
}

func modDescriptionUrl(modId int32) string {
	return fmt.Sprintf("%s/v1/mods/%d/description", baseUrl, modId)
}

// modFilesUrl builds a file-list request. An empty gameVersion and zero
// loaderType list all files unfiltered.
func modFilesUrl(modId int32, gameVersion string, loaderType int) string {
	params := url.Values{}
	params.Set("pageSize", strconv.Itoa(modFilesPageSize))
	if gameVersion != "" {
		params.Set("gameVersion", gameVersion)
	}
	if loaderType != 0 {
		params.Set("modLoaderType", strconv.Itoa(loaderType))
	}
	return fmt.Sprintf(
		"%s/v1/mods/%d/files?%s",
		baseUrl,
		modId,
		params.Encode(),
	)
}

func modFileURL(modId, fileId int32) string {
	return fmt.Sprintf("%s/v1/mods/%d/files/%d", baseUrl, modId, fileId)
}
