package curseforge

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/upstream"
	"github.com/mclucy/lucy/upstream/internal/providers/retry"
	"github.com/mclucy/lucy/version"
)

var _ upstream.HashLookup = (*Provider)(nil)

// fingerprintRequest is the body for POST /v1/fingerprints/432.
type fingerprintRequest struct {
	Fingerprints []uint32 `json:"fingerprints"`
}

// fingerprintMatch is one exact fingerprint match. The response's top-level
// ID is a project identity the official schema leaves unspecified, so matching
// correlates on the file's own fileFingerprint and takes project ownership
// from its modId.
type fingerprintMatch struct {
	ID   int32        `json:"id"`
	File fileResponse `json:"file"`
}

// fingerprintResponse wraps the /v1/fingerprints/432 response.
// Verified against https://docs.curseforge.com/rest-api/#get-fingerprints-matches
// Only exactMatches are decoded: partial and fuzzy matches do not describe the
// exact artifact on disk and must never stand in for one.
type fingerprintResponse struct {
	Data struct {
		ExactMatches []fingerprintMatch `json:"exactMatches"`
	} `json:"data"`
}

// ReleaseByHash identifies the installed artifact by its MurmurHash
// fingerprint and returns the release it was published as, in one lookup.
// A fingerprint with no exact match is a miss with no error.
func (p *Provider) ReleaseByHash(
	ctx context.Context,
	artifact upstream.ArtifactFingerprint,
) (
	upstream.Release,
	bool,
	error,
) {
	lookups := p.ReleasesByHash(
		ctx,
		[]upstream.ArtifactFingerprint{artifact},
	)
	result := lookups[0]
	return result.Release, result.Matched, result.Err
}

// ReleasesByHash resolves every fingerprint into the release it was published
// as, returning one result per input in input order.
//
// Fingerprints are deduplicated and looked up in bounded batches, so identical
// inputs share one lookup and the number of requests does not grow with a
// project's file count. Only exact matches count. An unknown fingerprint is a
// miss, not an error. A transient batch failure is retried with backoff and
// then isolated by splitting the batch within a bounded split budget; a part
// that still fails is an error for every input it covered. A throttle that
// asks for a delay ends the lookup: no smaller batch, refetch, or project
// fan-out is sent before that delay passes. An exact match whose file or
// project details cannot be completed is an incomplete lookup, reported as an
// error rather than a miss.
func (p *Provider) ReleasesByHash(
	ctx context.Context,
	artifacts []upstream.ArtifactFingerprint,
) []upstream.ArtifactReleaseLookup {
	results := make([]upstream.ArtifactReleaseLookup, len(artifacts))
	if len(artifacts) == 0 {
		return results
	}
	if err := ctx.Err(); err != nil {
		for i := range results {
			results[i].Err = err
		}
		return results
	}

	unique, indexByFingerprint := fingerprintIndex(artifacts, results)
	files, fileErrors, throttle := retry.Batch[uint32, fileResponse]{
		Size:    lookupBatchSize,
		Split:   retry.SplitBatches,
		Resolve: p.resolveFingerprintBatch,
	}.All(ctx, unique)
	for fingerprint, err := range fileErrors {
		failFingerprint(results, indexByFingerprint, fingerprint, err)
	}
	if throttle != nil {
		// Matched files still need requests to become releases.
		failFiles(results, indexByFingerprint, files, throttle)
		return results
	}
	throttle = p.refetchIncompleteFiles(ctx, files, indexByFingerprint, results)
	if throttle != nil {
		failFiles(results, indexByFingerprint, files, throttle)
		return results
	}
	p.fillReleases(ctx, files, indexByFingerprint, results)
	return results
}

// fingerprintIndex computes every artifact fingerprint and records computation
// failures on their results. It returns the distinct fingerprints in first-seen
// order and maps each fingerprint to the input positions that asked for it.
func fingerprintIndex(
	artifacts []upstream.ArtifactFingerprint,
	results []upstream.ArtifactReleaseLookup,
) ([]uint32, map[uint32][]int) {
	unique := make([]uint32, 0, len(artifacts))
	indexByFingerprint := make(map[uint32][]int, len(artifacts))
	for i, artifact := range artifacts {
		fingerprint, err := artifact.MurmurHash()
		if err != nil {
			results[i].Err = err
			continue
		}
		if _, ok := indexByFingerprint[fingerprint]; !ok {
			unique = append(unique, fingerprint)
		}
		indexByFingerprint[fingerprint] = append(
			indexByFingerprint[fingerprint],
			i,
		)
	}
	return unique, indexByFingerprint
}

// failFingerprint records one error for every input that asked for fingerprint,
// naming the fingerprint so a shared batch failure stays correlated per input.
func failFingerprint(
	results []upstream.ArtifactReleaseLookup,
	indexByFingerprint map[uint32][]int,
	fingerprint uint32,
	err error,
) {
	correlated := fmt.Errorf("fingerprint %d: %w", fingerprint, err)
	for _, i := range indexByFingerprint[fingerprint] {
		results[i].Err = correlated
	}
}

// failMatchedFile records err for every input whose exact match resolved to
// fingerprints and drops those matches so they cannot produce a release. A
// matched artifact whose details cannot be completed is an incomplete lookup,
// not a clean miss.
func failMatchedFile(
	results []upstream.ArtifactReleaseLookup,
	indexByFingerprint map[uint32][]int,
	files map[uint32]fileResponse,
	fingerprints []uint32,
	err error,
) {
	for _, fingerprint := range fingerprints {
		failFingerprint(results, indexByFingerprint, fingerprint, err)
		delete(files, fingerprint)
	}
}

// failFiles records err for every matched file and drops it, so a lookup that
// stops before its project fan-out reports an incomplete lookup instead of a
// clean miss.
func failFiles(
	results []upstream.ArtifactReleaseLookup,
	indexByFingerprint map[uint32][]int,
	files map[uint32]fileResponse,
	err error,
) {
	for fingerprint := range files {
		failFingerprint(results, indexByFingerprint, fingerprint, err)
		delete(files, fingerprint)
	}
}

// resolveFingerprintBatch resolves one request's fingerprints into files. A
// match is kept only when its wire fingerprint is in the uint32 fingerprint
// space, names a requested input, and the record carries file identity. A
// fingerprint the API omits stays a miss, unless the batch carries a match it
// cannot correlate: such a match proves the batch matched something, so any
// input it leaves undetermined is an incomplete lookup rather than a clean
// miss.
func (p *Provider) resolveFingerprintBatch(
	ctx context.Context,
	batch []uint32,
) (map[uint32]fileResponse, map[uint32]error, error) {
	matches, err := p.fingerprintMatches(ctx, batch)
	if err != nil && !errors.Is(err, errPartialLookupResponse) {
		return nil, nil, err
	}
	files := make(map[uint32]fileResponse, len(matches))
	errs := make(map[uint32]error)
	uncorrelated := 0
	for _, match := range matches {
		if match.File.FileFingerprint == nil {
			if len(batch) == 1 {
				errs[batch[0]] = fmt.Errorf(
					"curseforge: exact match for file %d has no fingerprint",
					match.File.ID,
				)
				continue
			}
			uncorrelated++
			continue
		}
		fingerprint, requested := match.requestedFingerprint(batch)
		if !requested {
			uncorrelated++
			continue
		}
		if match.File.ID == 0 || match.File.ModId == 0 {
			errs[fingerprint] = fmt.Errorf(
				"curseforge: exact fingerprint match for file %d is missing file identity",
				match.File.ID,
			)
			continue
		}
		if _, seen := files[fingerprint]; seen {
			continue
		}
		files[fingerprint] = match.File
	}
	if uncorrelated == 0 {
		return files, errs, nil
	}
	// The batch matched at least one file, but this record cannot be tied
	// to an input. Correlated matches stay matchable and inputs with a
	// more specific error keep it; the rest are undetermined, not missing.
	for _, fingerprint := range batch {
		if _, matched := files[fingerprint]; matched {
			continue
		}
		if errs[fingerprint] != nil {
			continue
		}
		errs[fingerprint] = fmt.Errorf(
			"curseforge: %d exact matches in a batch of %d fingerprints cannot be correlated, so fingerprint %d is undetermined",
			uncorrelated,
			len(batch),
			fingerprint,
		)
	}
	return files, errs, nil
}

// refetchIncompleteFiles replaces inline match records that lack release
// details with authoritative records from POST /v1/mods/files, batched by file
// ID. Once a refetch is required, an omitted, incomplete or contradictory
// authoritative record is an incomplete lookup for that input, never a
// fallback to partial inline data and never a clean miss. A throttle ends the
// fan-out; batches that were not sent report the same throttle.
func (p *Provider) refetchIncompleteFiles(
	ctx context.Context,
	files map[uint32]fileResponse,
	indexByFingerprint map[uint32][]int,
	results []upstream.ArtifactReleaseLookup,
) error {
	fileIDs := make([]int32, 0, len(files))
	fingerprintsByFileID := make(map[int32][]uint32, len(files))
	for fingerprint, file := range files {
		if file.completeForRelease() {
			continue
		}
		if _, ok := fingerprintsByFileID[file.ID]; !ok {
			fileIDs = append(fileIDs, file.ID)
		}
		fingerprintsByFileID[file.ID] = append(
			fingerprintsByFileID[file.ID],
			fingerprint,
		)
	}

	authoritative, fileErrors, throttle := retry.Batch[int32, fileResponse]{
		Size:  lookupBatchSize,
		Split: retry.SplitBatches,
		Resolve: func(
			ctx context.Context,
			batch []int32,
		) (map[int32]fileResponse, map[int32]error, error) {
			found, err := p.getModFilesByIds(ctx, batch)
			return found, nil, err
		},
	}.All(ctx, fileIDs)
	for fileID, err := range fileErrors {
		failMatchedFile(
			results,
			indexByFingerprint,
			files,
			fingerprintsByFileID[fileID],
			err,
		)
	}
	for _, fileID := range fileIDs {
		fingerprints := fingerprintsByFileID[fileID]
		if _, failed := fileErrors[fileID]; failed {
			continue
		}
		file, ok := authoritative[fileID]
		if !ok {
			failMatchedFile(
				results,
				indexByFingerprint,
				files,
				fingerprints,
				fmt.Errorf(
					"curseforge: exact file %d is missing from the mod files lookup",
					fileID,
				),
			)
			continue
		}
		p.applyAuthoritativeFile(
			results,
			indexByFingerprint,
			files,
			fingerprints,
			file,
		)
	}
	return throttle
}

// applyAuthoritativeFile validates one authoritative file record against the
// exact matches that asked for it and replaces their inline records.
func (p *Provider) applyAuthoritativeFile(
	results []upstream.ArtifactReleaseLookup,
	indexByFingerprint map[uint32][]int,
	files map[uint32]fileResponse,
	fingerprints []uint32,
	file fileResponse,
) {
	if file.ModId == 0 {
		failMatchedFile(
			results,
			indexByFingerprint,
			files,
			fingerprints,
			fmt.Errorf(
				"curseforge: file %d lookup returned no project identity",
				file.ID,
			),
		)
		return
	}
	for _, fingerprint := range fingerprints {
		if file.FileFingerprint != nil &&
			*file.FileFingerprint != int64(fingerprint) {
			failFingerprint(
				results,
				indexByFingerprint,
				fingerprint,
				fmt.Errorf(
					"curseforge: file %d has fingerprint %d, exact match reported %d",
					file.ID,
					*file.FileFingerprint,
					fingerprint,
				),
			)
			delete(files, fingerprint)
			continue
		}
		exactModID := files[fingerprint].ModId
		if file.ModId != exactModID {
			failFingerprint(
				results,
				indexByFingerprint,
				fingerprint,
				fmt.Errorf(
					"curseforge: file %d belongs to mod %d, exact match reported mod %d",
					file.ID,
					file.ModId,
					exactModID,
				),
			)
			delete(files, fingerprint)
			continue
		}
		if !file.completeForRelease() {
			failFingerprint(
				results,
				indexByFingerprint,
				fingerprint,
				fmt.Errorf(
					"curseforge: file %d lookup returned incomplete release details",
					file.ID,
				),
			)
			delete(files, fingerprint)
			continue
		}
		files[fingerprint] = file
	}
}

// fillReleases resolves each matched file's project through POST /v1/mods and
// converts the pair into a release. An exact match whose project the API omits
// or serves without a slug is an incomplete lookup: the release has no project
// identity to name. A throttle stops the project fan-out without sending the
// batches that remain; releases already resolved from earlier batches are
// still returned.
func (p *Provider) fillReleases(
	ctx context.Context,
	files map[uint32]fileResponse,
	indexByFingerprint map[uint32][]int,
	results []upstream.ArtifactReleaseLookup,
) {
	modIDs := make([]int32, 0, len(files))
	seen := make(map[int32]struct{}, len(files))
	for _, file := range files {
		if _, ok := seen[file.ModId]; ok {
			continue
		}
		seen[file.ModId] = struct{}{}
		modIDs = append(modIDs, file.ModId)
	}

	mods, modErrors, throttle := retry.Batch[int32, modResponse]{
		Size:  lookupBatchSize,
		Split: retry.SplitBatches,
		Resolve: func(
			ctx context.Context,
			batch []int32,
		) (map[int32]modResponse, map[int32]error, error) {
			found, err := p.getModsByIds(ctx, batch)
			if err != nil {
				return nil, nil, err
			}
			byID := make(map[int32]modResponse, len(found))
			for _, mod := range found {
				byID[mod.ID] = mod
			}
			return byID, nil, nil
		},
	}.All(ctx, modIDs)

	for fingerprint, file := range files {
		if err := modErrors[file.ModId]; err != nil {
			failFingerprint(results, indexByFingerprint, fingerprint, err)
			continue
		}
		mod, ok := mods[file.ModId]
		if !ok {
			if throttle != nil {
				failFingerprint(
					results,
					indexByFingerprint,
					fingerprint,
					throttle,
				)
				continue
			}
			failFingerprint(
				results,
				indexByFingerprint,
				fingerprint,
				fmt.Errorf(
					"curseforge: project %d is missing from the mods lookup for exact file %d",
					file.ModId,
					file.ID,
				),
			)
			continue
		}
		if mod.Slug == "" {
			failFingerprint(
				results,
				indexByFingerprint,
				fingerprint,
				fmt.Errorf(
					"curseforge: project %d has no slug",
					file.ModId,
				),
			)
			continue
		}
		release := p.releaseFromCurseForgeFile(&mod, &file)
		for _, i := range indexByFingerprint[fingerprint] {
			results[i] = upstream.ArtifactReleaseLookup{
				Release: release,
				Matched: true,
			}
		}
	}
}

// fingerprintMatches returns CurseForge's exact matches for a sorted batch.
// A 404 reports an empty match set. A partial result must be correlated per input.
// Docs: https://docs.curseforge.com/rest-api/#get-fingerprints-matches
func (p *Provider) fingerprintMatches(
	ctx context.Context,
	fingerprints []uint32,
) ([]fingerprintMatch, error) {
	if len(fingerprints) == 0 {
		return nil, nil
	}
	u := fmt.Sprintf("%s/v1/fingerprints/%d", baseUrl, minecraftGameId)
	var resp fingerprintResponse
	err := p.readPost(
		ctx,
		u,
		fingerprintRequest{Fingerprints: fingerprints},
		&resp,
		func(resp *fingerprintResponse) error {
			if resp.Data.ExactMatches == nil {
				return fmt.Errorf("curseforge: fingerprint response has no exactMatches array")
			}
			for _, match := range resp.Data.ExactMatches {
				if _, requested := match.requestedFingerprint(fingerprints); !requested ||
					match.File.ID == 0 || match.File.ModId == 0 {
					return errPartialLookupResponse
				}
			}
			return nil
		},
	)
	if err != nil {
		if errors.Is(err, errPartialLookupResponse) {
			return resp.Data.ExactMatches, err
		}
		if isNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return resp.Data.ExactMatches, nil
}

func (m *fingerprintMatch) requestedFingerprint(sorted []uint32) (uint32, bool) {
	wire := m.File.FileFingerprint
	if wire == nil || *wire < 0 || *wire > math.MaxUint32 {
		return 0, false
	}
	fingerprint := uint32(*wire)
	_, requested := slices.BinarySearch(sorted, fingerprint)
	return fingerprint, requested
}

// releaseFromCurseForgeFile converts a project and one of its exact files into
// the release the file was published as.
func (p *Provider) releaseFromCurseForgeFile(
	mod *modResponse,
	file *fileResponse,
) upstream.Release {
	gameVersions, loaders := splitGameVersions(file.GameVersions)
	return upstream.Release{
		Ref: catalog.VersionedRef{
			Name:      catalog.Name(mod.Slug),
			Provider:  p.Provider(),
			Ecosystem: platformFromCurseForgeFile(mod, file),
			Version:   version.Version(file.DisplayName),
		},
		Candidate:         candidateFromCurseForgeFile(mod.ID, *file),
		MinecraftVersions: gameVersions,
		Loaders:           loaders,
	}
}

func platformFromCurseForgeFile(
	mod *modResponse,
	file *fileResponse,
) catalog.Ecosystem {
	for _, idx := range mod.LatestFilesIndexes {
		if idx.FileId == file.ID && idx.ModLoader != nil {
			return platformFromCurseForgeModLoader(*idx.ModLoader)
		}
	}
	return catalog.EcosystemUnspecified
}

func platformFromCurseForgeModLoader(loader int32) catalog.Ecosystem {
	if ecosystem, ok := curseForgeEcosystemsByLoader[loader]; ok {
		return ecosystem
	}
	return catalog.EcosystemUnspecified
}
