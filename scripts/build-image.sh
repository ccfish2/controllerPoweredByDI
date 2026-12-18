#!/usr/bin/env bash

set -o errexit
set -o pipefail
set -o nounset

MAKER_IMAGE="${MAKER_IMAGE:-quay.io/ccfish2/image-maker:7de7f1c855ce063bdbe57fdfb28599a3ad5ec8f1@sha256:dde8500cbfbb6c41433d376fdfcb3831e2df9cec50cf4f49e8553dc6eba74e72}"

with_root_context="${ROOT_CONTEXT:-false}"

if [ "$#" -lt 5 ] ; then
  echo "Usage: $0 IMAGE_NAME IMAGE_DIR PLATFORM OUTPUT BUILDER [REGISTRY ...]"
  echo "Use OUTPUT=local to load the image into the local Docker daemon."
  exit 1
fi

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

root_dir="$(git rev-parse --show-toplevel)"

cd "${root_dir}"

image_name="${1}"
image_dir="${2}"

platform="${3}"
output="${4}"
builder="${5}"

shift 5

registries=("${@}")
local_build="false"
if [ "${output}" = "local" ] ; then
  local_build="true"
  output=""
  if [ "${#registries[@]}" -ne 0 ] ; then
    echo "Do not specify registries when OUTPUT=local"
    exit 1
  fi
fi

if [ "${with_root_context}" = "false" ] ; then
  image_tag="$("${script_dir}/make-image-tag.sh" "${image_dir}")"
else
  image_tag="$("${script_dir}/make-image-tag.sh")"
fi

tag_args=()
if [ "${local_build}" = "true" ] ; then
  tag_args+=(--tag "${image_name}:${image_tag}")
else
  if [ "${#registries[@]}" -eq 0 ] ; then
    echo "At least one registry is required unless OUTPUT=local"
    exit 1
  fi
  for registry in "${registries[@]}" ; do
    tag_args+=(--tag "${registry}/${image_name}:${image_tag}")
  done
fi

check_image_tag() {
  if [ -n "${MAKER_CONTAINER+x}" ] ; then
    crane digest "${1}" || (echo "error: crane returned $?" ; return 1)
  else
    docker run --env DOCKER_HUB_PUBLIC_ACCESS_ONLY=true --env QUAY_PUBLIC_ACCESS_ONLY=true --rm --volume "${root_dir}:/src" --workdir /src "${MAKER_IMAGE}" crane digest "${1}" || (echo "error: crane returned $?" ; return 1)
  fi
}

check_registries() {
  for registry in "${registries[@]}" ; do
    i="${registry}/${image_name}:${image_tag}"
    if ! check_image_tag "${i}" ; then
      echo "${i} doesn't exist"
      return 1
    fi
  done
}

do_build="${FORCE:-false}"

# Local builds should always rebuild and load the result, rather than checking
# whether the same Git-derived tag happens to exist in a remote registry.
if [ "${local_build}" = "true" ] ; then
  do_build="true"
fi

if [ "${do_build}" = "true" ] ; then
  echo "will force-build ${image_name}:${image_tag} without checking the registries"
fi

if [ "${do_build}" = "false" ] ; then
  case "${image_tag}" in
    *-dev)
      echo "will build ${image_name}:${image_tag} as it has dev suffix"
      do_build="true"
      ;;
    *-wip)
      echo "will build ${image_name}:${image_tag} as it has wip suffix"
      do_build="true"
      ;;
    *)
      if check_registries ; then
        echo "image ${image_name}:${image_tag} is already present in all of the registries"
        exit 0
      else
        echo "will build ${image_name}:${image_tag} as it's either a new version or not present in all of the registries"
        do_build="true"
      fi
      ;;
  esac
fi

do_test="${TEST:-false}"

run_buildx() {
  build_args=(
    "--platform=${platform}"
    "--builder=${builder}"
    "--target=release"
    "--file=${image_dir}/Dockerfile"
  )
  if [ "${with_root_context}" = "false" ] ; then
    build_args+=("${image_dir}")
  else
    build_args+=("${root_dir}")
  fi
  if [ "${do_test}" = "true" ] ; then
    test_args=("${build_args[@]}")
    for i in "${!test_args[@]}" ; do
      if [ "${test_args[$i]}" = "--target=release" ] ; then
        test_args[$i]="--target=test"
        break
      fi
    done
    if ! docker buildx build "${test_args[@]}" ; then
      exit 1
    fi
  fi

  if [ "${local_build}" = "true" ] ; then
    # The Docker exporter (--load) supports a single target platform.
    docker buildx build --load "${tag_args[@]}" "${build_args[@]}"
  else
    docker buildx build --output="${output}" "${tag_args[@]}" "${build_args[@]}"
  fi
}

if [ "${do_build}" = "true" ] ; then
  echo "building ${image_name}:${image_tag}"
  set -o xtrace
  if ! run_buildx ; then
    if [ -n "${DEBUG+x}" ] ; then
      buildkitd_container="$(docker ps --filter "ancestor=moby/buildkit:buildx-stable-1" --filter "name=${builder}" --format "{{.ID}}")"
      docker logs "${buildkitd_container}"
    fi
    exit 1
  fi
fi
