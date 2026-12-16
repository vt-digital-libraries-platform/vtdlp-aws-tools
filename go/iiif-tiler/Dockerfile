# iiif-tiler: multi-stage build (D21). See README.md for multi-arch builds.
#
# Debian's libvips42t64 package depends on ImageMagick, poppler, OpenEXR,
# librsvg, HDF5 and more, which would more than double the runtime image.
# Instead the builder compiles libvips 8.16.1 (trixie's version, which the
# vipsgen vips816 binding targets) with only the loaders the job needs:
# JPEG, PNG (spng), TIFF, GIF (built-in nsgif) and lcms for ICC conversion.

# Release version, stamped into the binary and the image label.
ARG VERSION=2.0.0

FROM golang:1.27.5-trixie AS builder
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      meson ninja-build pkg-config xz-utils \
      libglib2.0-dev libexpat1-dev zlib1g-dev libjpeg62-turbo-dev libspng-dev \
      libtiff-dev liblcms2-dev libhwy-dev \
 && rm -rf /var/lib/apt/lists/*

# The version is fixed by the checksum and by the vips816 binding.
ADD --checksum=sha256:d114d7c132ec5b45f116d654e17bb4af84561e3041183cd4bfd79abfb85cf724 \
    https://github.com/libvips/libvips/releases/download/v8.16.1/vips-8.16.1.tar.xz /tmp/vips.tar.xz
RUN mkdir /tmp/vips && tar -xJf /tmp/vips.tar.xz -C /tmp/vips --strip-components=1 \
 && cd /tmp/vips \
 && meson setup build --prefix=/usr/local --libdir=lib --buildtype=release \
      -Dauto_features=disabled -Dmodules=disabled -Dintrospection=disabled \
      -Ddeprecated=false -Dexamples=false -Dcplusplus=false \
      -Dppm=false -Danalyze=false -Dradiance=false \
      -Djpeg=enabled -Dspng=enabled -Dtiff=enabled -Dnsgif=true \
      -Dlcms=enabled -Dhighway=enabled -Dzlib=enabled \
 && meson install -C build \
 && ldconfig \
 && rm -rf /tmp/vips /tmp/vips.tar.xz

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION
RUN CGO_ENABLED=1 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/iiif-tiler .

FROM debian:trixie-slim
ARG VERSION
LABEL org.opencontainers.image.title="iiif-tiler" \
      org.opencontainers.image.description="IIIF Image API 2 level0 tiles and Presentation 2 manifests, run as an AWS Batch job" \
      org.opencontainers.image.version="${VERSION}"
# Runtime libraries of the libvips build above.
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      libglib2.0-0t64 libexpat1 zlib1g libjpeg62-turbo libspng0 \
      libtiff6 liblcms2-2 libhwy1t64 \
 && rm -rf /var/lib/apt/lists/*
# CA roots for S3: only the bundle Go reads, since the ca-certificates package
# would also install the openssl CLI.
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
# One copy, under its soname (the build's libvips.so.42 is a symlink).
COPY --from=builder /usr/local/lib/libvips.so.42 /usr/local/lib/libvips.so.42
COPY --from=builder /out/iiif-tiler /usr/local/bin/iiif-tiler
RUN ldconfig
# An unprivileged numeric user; per-job temp folders go under /tmp (TMPDIR).
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/iiif-tiler"]
