#!/usr/bin/env bash
# Publishes the already-verified dist/ payload. GitHub creates the tag when
# publishing the draft, using the exact commit SHA supplied at draft creation.
set -euo pipefail

repo=${GITHUB_REPOSITORY:?missing repository}
sha=${GITHUB_SHA:?missing dispatch SHA}
version=${VERSION:?missing release version}
prerelease=${PRERELEASE:?missing prerelease flag}
state=${RUNNER_TEMP:?missing runner temp directory}/svibe-draft-id

die() { printf '::error::%s\n' "$*" >&2; exit 1; }

require_unused_tag() {
	local refs
	# The matching-refs endpoint distinguishes absence (empty result) from an
	# API error. Match the whole ref, not the prefix returned by the endpoint.
	refs=$(gh api "repos/$repo/git/matching-refs/tags/$version" --jq '.[].ref')
	if grep -Fxq "refs/tags/$version" <<< "$refs"; then
		die "tag '$version' already exists; refusing to use it"
	fi
}

publish() {
	local releases id asset name expected uploaded current
	[[ ! -e "$state" ]] || die 'this runner already recorded a draft'
	require_unused_tag
	releases=$(gh api --paginate "repos/$repo/releases?per_page=100" --jq '.[].tag_name')
	if grep -Fxq "$version" <<< "$releases"; then
		die "a release or draft for '$version' already exists"
	fi

	# Unlike a release lookup by tag, uploading and publishing by ID never
	# selects another draft with the same tag name.
	id=$(gh api --method POST "repos/$repo/releases" \
		-f tag_name="$version" -f target_commitish="$sha" -f name="$version" \
		-F draft=true -F prerelease="$prerelease" -F generate_release_notes=true --jq .id)
	[[ "$id" =~ ^[1-9][0-9]*$ ]] || die 'GitHub did not return a release draft ID'
	printf '%s\n' "$id" > "$state"
	printf 'Created draft %s for %s at %s\n' "$id" "$version" "$sha"

	local assets=(dist/svibe_"$version"_*.tar.gz dist/svibe_"$version"_*.zip dist/checksums.txt)
	expected=$(
		for asset in "${assets[@]}"; do printf '%s\n' "${asset##*/}"; done | LC_ALL=C sort
	)
	for asset in "${assets[@]}"; do
		name=${asset##*/}
		curl --disable --fail-with-body --silent --show-error \
			-H "Authorization: Bearer ${GH_TOKEN:?missing GitHub token}" \
			-H 'Content-Type: application/octet-stream' \
			--url-query "name=$name" --data-binary "@$asset" \
			"https://uploads.github.com/repos/$repo/releases/$id/assets" > /dev/null
	done

	# Check that all assets are attached and GitHub marks each as uploaded.
	uploaded=$(gh api "repos/$repo/releases/$id/assets" --jq '.[] | if .state == "uploaded" then .name else error("asset not uploaded") end' | LC_ALL=C sort)
	[[ "$uploaded" == "$expected" ]] || die "asset set on draft $id does not match the build"

	current=$(gh api "repos/$repo/releases/$id" --jq '[.draft, .tag_name, .target_commitish, .prerelease] | @tsv')
	[[ "$current" == "true"$'\t'"$version"$'\t'"$sha"$'\t'"$prerelease" ]] || die "release $id is no longer the expected draft"
	require_unused_tag

	# A cancelled or disconnected client cannot know if GitHub has committed
	# publication. Record the attempt first so cleanup cannot race with it.
	: > "$state.publishing"
	gh api --method PATCH "repos/$repo/releases/$id" \
		-f tag_name="$version" -f target_commitish="$sha" -F draft=false --jq .html_url
}

cleanup() {
	local id current
	[[ -s "$state" ]] || return 0
	read -r id < "$state"
	[[ "$id" =~ ^[1-9][0-9]*$ ]] || die 'refusing to clean up an invalid draft ID'
	if [[ -e "$state.publishing" ]]; then
		printf '::warning::Publication was attempted for release %s; inspect it before retrying\n' "$id"
		return
	fi
	if [[ "$prerelease" == true ]]; then
		printf 'Preserving prerelease draft %s for inspection\n' "$id"
		return
	fi

	# Look up the exact ID. Empty success means it was already deleted.
	current=$(gh api --paginate "repos/$repo/releases?per_page=100" \
		--jq ".[] | select(.id == $id) | [.draft, .tag_name, .target_commitish] | @tsv")
	if [[ -z "$current" ]]; then
		return
	fi
	if [[ "$current" != "true"$'\t'"$version"$'\t'"$sha" ]]; then
		printf '::warning::Release %s was published or changed; inspect it before retrying\n' "$id"
		return
	fi
	if ! gh api --method DELETE "repos/$repo/releases/$id" --silent; then
		die "could not delete draft $id; inspect it before retrying"
	fi
	printf 'Deleted unpublished draft %s\n' "$id"
}

case "${1:-}" in
	publish) publish ;;
	cleanup) cleanup ;;
	*) die 'usage: publish-release.sh publish|cleanup' ;;
esac
