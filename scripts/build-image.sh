#!/usr/bin/env bash

set -o errexit
set -o pipefail
set -o nounset

MAKER_IMAGE="${MAKER_IMAGE:-quay.io/ccfish2/image-maker:7de7f1c855ce063bdbe57fdfb28599a3ad5ec8f1@sha256:dde8500cbfbb6c41433d376fdfcb3831e2df9cec50cf4f49e8553dc6eba74e72}"
with_root_context="${ROOT_CONTEXT:-false}"

if [ "$#" -lt 5 ] ; then
  echo "Usage: $0 IMAGE_NAME IMAGE_DIR PLATFORM OUTPUT BUILDER [REGISTRY ...]"
  echo "  OUTPUT=local  Build and load into the local Docker daemon (no registry args)."
  echo "  OUTPUT=push   Build and push to each supplied registry."
  echo "  Other OUTPUT values are passed through to buildx --output."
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
registries=()
if [ "$#" -gt 0 ] ; then
  registries=("${@}")
fi

local_build="false"
push_build="false"
case "${output}" in
  local)
    local_build="true"
    output=""
    if [ "${#registries[@]}" -ne 0 ] ; then
      echo "ERROR: Do not specify registries when OUTPUT=local" >&2
      exit 1
    fi
    ;;
  push)
    push_build="true"
    output=""
    if [ "${#registries[@]}" -eq 0 ] ; then
      echo "ERROR: At least one registry is required when OUTPUT=push" >&2
      exit 1
    fi
    ;;
esac

dockerfile="${image_dir}/Dockerfile"
if [ "${image_name}" = "dolphin-node-agent" ] ; then
  dockerfile="${image_dir}/Dockerfile.node-agent"
  if [ "${with_root_context}" != "true" ] ; then
    echo "ERROR: dolphin-node-agent image builds require ROOT_CONTEXT=true" >&2
    exit 1
  fi
fi

if [ ! -f "${dockerfile}" ] ; then
  echo "ERROR: Dockerfile not found: ${dockerfile}" >&2
  exit 1
fi

# make-image-tag.sh must emit one clean tag. Keep the final line in case the
# helper (or a wrapped version of it) also emits diagnostic output.
if [ "${with_root_context}" = "false" ] ; then
  image_tag="$("${script_dir}/make-image-tag.sh" "${image_dir}" | tail -n 1)"
else
  image_tag="$("${script_dir}/make-image-tag.sh" | tail -n 1)"
fi

# Docker tags: [A-Za-z0-9_][A-Za-z0-9_.-]{0,127}
if [ -z "${image_tag}" ] || [ "${#image_tag}" -gt 128 ] || [[ ! "${image_tag}" =~ ^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$ ]] ; then
  echo "ERROR: Invalid Docker image tag generated: '${image_tag}'" >&2
  exit 1
fi

tag_args=()
if [ "${local_build}" = "true" ] ; then
  tag_args+=(--tag "${image_name}:${image_tag}")
else
  for registry in "${registries[@]}" ; do
    tag_args+=(--tag "${registry}/${image_name}:${image_tag}")
  done
fi

check_image_tag() {
  local image_ref="${1}"
  if [ -n "${MAKER_CONTAINER+x}" ] ; then
    crane digest "${image_ref}"
  else
    docker run --env DOCKER_HUB_PUBLIC_ACCESS_ONLY=true --env QUAY_PUBLIC_ACCESS_ONLY=true \
      --rm --volume "${root_dir}:/src" --workdir /src "${MAKER_IMAGE}" \
      crane digest "${image_ref}"
  fi
}

check_registries() {
  local registry image_ref
  for registry in "${registries[@]}" ; do
    image_ref="${registry}/${image_name}:${image_tag}"
    if ! check_image_tag "${image_ref}" ; then
      echo "${image_ref} doesn't exist"
      return 1
    fi
  done
}

do_build="${FORCE:-false}"

# Local mode always rebuilds; it must not be short-circuited by remote checks.
if [ "${local_build}" = "true" ] ; then
  do_build="true"
fi

if [ "${do_build}" = "true" ] ; then
  echo "will force-build ${image_name}:${image_tag}"
fi

if [ "${do_build}" = "false" ] ; then
  case "${image_tag}" in
    *-dev|*-wip)
      echo "will build ${image_name}:${image_tag} because it has a dev/wip suffix"
      do_build="true"
      ;;
    *)
      if check_registries ; then
        echo "image ${image_name}:${image_tag} is already present in all registries; skipping build"
        exit 0
      else
        echo "will build ${image_name}:${image_tag} because it is new or missing from a registry"
        do_build="true"
      fi
      ;;
  esac
fi

do_test="${TEST:-false}"

run_buildx() {
  local build_args test_args i
  build_args=(
    "--platform=${platform}"
    "--builder=${builder}"
    "--target=release"
    "--file=${dockerfile}"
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
    docker buildx build "${test_args[@]}"
  fi

  if [ "${local_build}" = "true" ] ; then
    echo "Loading ${image_name}:${image_tag} into the local Docker daemon"
    docker buildx build --load "${tag_args[@]}" "${build_args[@]}"
  elif [ "${push_build}" = "true" ] ; then
    echo "Building and pushing ${image_name}:${image_tag} to: ${registries[*]}"
    docker buildx build --push "${tag_args[@]}" "${build_args[@]}"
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
      if [ -n "${buildkitd_container}" ] ; then
        docker logs "${buildkitd_container}"
      fi
    fi
    exit 1
  fi
fi
