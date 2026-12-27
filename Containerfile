# syntax=docker/dockerfile:1
# SPDX-FileCopyrightText: © 2026 Nfrastack <code@nfrastack.com>
#
# SPDX-License-Identifier: MIT

ARG BASE_IMAGE

FROM ${BASE_IMAGE} AS php-tools-builder

ARG GOLANG_VERSION="1.27.5"

ENV \
    IMAGE_NAME="nfrastack/nginx-php-fpm" \
    IMAGE_REPO_URL="https://github.com/nfrastack/container-nginx-php-fpm/"

WORKDIR /usr/src

COPY nfx/plugins/nginx-php-fpm/php-tools/go.mod nfx/plugins/nginx-php-fpm/php-tools/go.sum ./

RUN \
    nfx package build go ${GOLANG_VERSION} buildtime && \
    go mod download

COPY nfx/plugins/nginx-php-fpm/php-tools/main.go nfx/plugins/nginx-php-fpm/php-tools/plan.go nfx/plugins/nginx-php-fpm/php-tools/ext.go ./

COPY nfx/plugins/nginx-php-fpm/php-tools/php/ ./php/

RUN \
    CGO_ENABLED=0 go build \
                            -trimpath \
                            -mod=mod \
                            -ldflags "-s -w" -o /nfrastack/php-tools . \
                            && \
    \
    ln -s php-tools /nfrastack/php-plan && \
    ln -s php-tools /nfrastack/php-ext

FROM ${BASE_IMAGE} AS php-builder

ENV \
    IMAGE_NAME="nfrastack/nginx-php-fpm" \
    IMAGE_REPO_URL="https://github.com/nfrastack/container-nginx-php-fpm/"

COPY --from=php-tools-builder /nfrastack/php-tools /usr/local/bin/php-tools
COPY --from=php-tools-builder /nfrastack/php-plan /usr/local/bin/php-plan
COPY --from=php-tools-builder /nfrastack/php-ext /usr/local/bin/php-ext

SHELL ["/bin/bash", "-c"]

ARG PHP_VERSION=""
ARG PHP_BASE=""
ARG PHP_BUILD_MODULES="core"
ARG PHP_SHA256=""

COPY CHANGELOG.md LICENSE README.md build-rules /usr/src/container/

RUN \
    --mount=type=bind,source=rootfs/container/data/php/modules.yaml,target=/run/php-modules.yaml,readonly --mount=type=bind,source=patches,target=/patches,readonly <<'SH'
    set -ea
    . /etc/os-release
    DISTRO="${ID:-alpine}"
    case "${DISTRO}" in
        alpine|debian) ;;
        *) echo "Unsupported distro for source build: ${DISTRO}" >&2; exit 1 ;;
    esac
    requested_modules="${PHP_BUILD_MODULES:-core}"
    eval "$(php-plan --registry /run/php-modules.yaml --modules "${requested_modules}" --php-version "${PHP_BASE:-${PHP_VERSION:-8.6}}" --distro "${DISTRO}" --format shell)"
    if [ -z "${PHP_VERSION}" ] || [[ "${PHP_VERSION}" =~ ^[0-9]+\.[0-9]+$ ]]; then
        PHP_VERSION="${PHP_RESOLVED_PHP_VERSION}"
    fi
    PHP_SHA256="${PHP_SHA256:-${PHP_RESOLVED_PHP_SHA256}}"
    PHP_BASE="${PHP_BASE:-${PHP_VERSION%.*}}"
    export PHP_BASE
    php_sysconfdir="/etc/php${PHP_BASE/./}"

    PHP_BUILD_DEPS_ALPINE=" \
                                build-base \
                                curl \
                                coreutils \
                                grep \
                                sed \
                                autoconf \
                                bison \
                                re2c \
                                pkgconf \
                                dpkg-dev \
                                dpkg \
                                file \
                                linux-headers \
                                patch \
                                perl \
                                argon2-dev \
                                pcre2-dev \
                                ${PHP_EXTRA_BUILD_DEPS} \
                            "
    PHP_RUN_DEPS_ALPINE=" \
                                argon2-libs \
                                pcre2 \
                                ${PHP_EXTRA_RUN_DEPS} \
                            "
    PHP_BUILD_DEPS_DEBIAN=" \
                                build-essential \
                                autoconf \
                                bison \
                                re2c \
                                pkg-config \
                                dpkg-dev \
                                file \
                                patch \
                                perl \
                                curl \
                                ca-certificates \
                                xz-utils \
                                libargon2-dev \
                                libpcre2-dev \
                                ${PHP_EXTRA_BUILD_DEPS} \
                            "
    PHP_RUN_DEPS_DEBIAN=" \
                            libargon2-1 \
                            libpcre2-8-0 \
                            ${PHP_EXTRA_RUN_DEPS} \
                            "
    case "${DISTRO}" in
        alpine) PHP_RUN_DEPS_RESOLVED="${PHP_RUN_DEPS_ALPINE}" ;;
        debian) PHP_RUN_DEPS_RESOLVED="${PHP_RUN_DEPS_DEBIAN}" ;;
    esac

    BUILD_ENV=" \
                    10-nginx/NGINX_CREATE_SAMPLE_HTML=FALSE \
                    10-nginx/NGINX_INDEX_FILE=index.php \
                    "
    for module in $(php-plan --registry /run/php-modules.yaml --php-version "${PHP_BASE}" --distro "${DISTRO}" --format list); do
        enabled=FALSE
        case " ${PHP_RESOLVED_MODULES} " in
            *" ${module} "*) enabled=TRUE ;;
        esac
        BUILD_ENV+="\
                    20-php-fpm/PHP_MODULE_ENABLE_${module^^}=${enabled}"
    done
    nfx build log image
    nfx package update
    nfx package upgrade
    nfx package install \
                        PHP_BUILD_DEPS \
                        PHP_RUN_DEPS

    OPENSSL_COMPAT_VERSION="1.1.1w"
    OPENSSL_COMPAT_SHA256="cf3098950cb4d853ad95c0841f1f9c6d3dc102dccfcacd521d93925208b76ac8"
    LIBXML2_COMPAT_VERSION="2.9.14"
    LIBXML2_COMPAT_SHA256="60d74a257d1ccec0475e749cba2f21559e48139efba6ff28224357c7c798dfee"
    case "${PHP_BASE}" in
        7.3|7.4|8.0)
            echo "Building static compat libs for PHP ${PHP_BASE} (OpenSSL 1.1 + libxml2 2.9)"
            mkdir -p \
                        /opt/php-compat \
                        /usr/src/compat
            nfx fetch --timeout 10m -o /usr/src/compat/openssl.tar.gz "https://www.openssl.org/source/openssl-${OPENSSL_COMPAT_VERSION}.tar.gz"
            echo "${OPENSSL_COMPAT_SHA256} */usr/src/compat/openssl.tar.gz" | sha256sum -c -
            tar xzf /usr/src/compat/openssl.tar.gz -C /usr/src/compat
            cd /usr/src/compat/openssl-${OPENSSL_COMPAT_VERSION}
            case "$(uname -m)" in
                x86_64) OPENSSL_TARGET="linux-x86_64" ;;
                aarch64) OPENSSL_TARGET="linux-aarch64" ;;
                *) OPENSSL_TARGET="linux-generic64" ;;
            esac
            ./Configure --prefix=/opt/php-compat no-shared no-tests -fPIC "${OPENSSL_TARGET}" > /dev/null
            make -j"$(nproc)" > /dev/null
            make install_sw > /dev/null
            cd /usr/src/compat
            nfx fetch --timeout 10m -o /usr/src/compat/libxml2.tar.xz "https://download.gnome.org/sources/libxml2/2.9/libxml2-${LIBXML2_COMPAT_VERSION}.tar.xz"
            echo "${LIBXML2_COMPAT_SHA256} */usr/src/compat/libxml2.tar.xz" | sha256sum -c -
            tar xJf /usr/src/compat/libxml2.tar.xz -C /usr/src/compat
            cd /usr/src/compat/libxml2-${LIBXML2_COMPAT_VERSION}
            CFLAGS="-fPIC -O2" ./configure --prefix=/opt/php-compat --disable-shared --enable-static --without-python --without-lzma > /dev/null
            make -j"$(nproc)" > /dev/null
            make install > /dev/null
            rm -rf /usr/src/compat
            export PATH="/opt/php-compat/bin:${PATH}"
            export PKG_CONFIG_PATH="/opt/php-compat/lib/pkgconfig:${PKG_CONFIG_PATH:-}"
            export CPPFLAGS="-I/opt/php-compat/include ${CPPFLAGS:-}"
            export LDFLAGS="-L/opt/php-compat/lib ${LDFLAGS:-}"
            export CFLAGS="-fPIC -O2 -std=gnu17 -Wno-error=incompatible-pointer-types -Wno-error=implicit-function-declaration -Wno-error=implicit-int ${CFLAGS:-}"
            export CXXFLAGS="-fPIC -O2 -std=gnu++17 -Wno-error=incompatible-pointer-types ${CXXFLAGS:-}"
        ;;
    esac

    if [ "${DISTRO}" = "debian" ] && { echo " ${PHP_PECL_INSTALLS} " | grep -q ' imap=' || echo " ${PHP_BUNDLED_MODULES} " | grep -q ' imap '; }; then
        echo "Building c-client for Debian"
        mkdir -p /usr/src/c-client
        nfx fetch --timeout 10m -o /usr/src/c-client/imap.tar.gz "https://codeload.github.com/uw-imap/imap/tar.gz/refs/tags/imap-2007f_upstream"
        tar xzf /usr/src/c-client/imap.tar.gz -C /usr/src/c-client --strip-components=1
        cd /usr/src/c-client
        for patch_file in /patches/c-client-*.patch; do
            [ -f "${patch_file}" ] || continue
            patch -p1 < "${patch_file}"
        done
        sed -e "s:-g -fno-omit-frame-pointer -O6:\${CFLAGS}:" \
            -e "s:SSLDIR=/usr/local/ssl:SSLDIR=/usr:" \
            -e "s:SSLCERTS=\$(SSLDIR)/certs:SSLCERTS=/etc/ssl/certs:" \
            -e "s:^CC=.*:CC=${CC:-cc}:" \
            -i src/osdep/unix/Makefile
        export CFLAGS="${CFLAGS:-} -fPIC"
        export GCCCFLAGS="${CFLAGS} -fpermissive"
        yes "y" | make -j1 slx SPECIALAUTHENTICATORS=ssl SSLTYPE=unix \
            EXTRACFLAGS="${CFLAGS} -fPIC -fpermissive" \
            EXTRALDFLAGS="${LDFLAGS:-}"
        mkdir -p /usr/local/include/c-client /usr/local/lib
        install -m644 c-client/*.h /usr/local/include/c-client/
        install -m644 c-client/linkage.c /usr/local/include/c-client/
        install -m755 c-client/libc-client.so.1.0.0 /usr/local/lib/
        ln -sf libc-client.so.1.0.0 /usr/local/lib/libc-client.so
        ln -sf libc-client.so.1.0.0 /usr/local/lib/libc-client.so.1
        ldconfig
        cd /
        rm -rf /usr/src/c-client
    fi


    mkdir -p /usr/src/php
    nfx fetch --timeout 15m -o /usr/src/php.tar.gz "https://www.php.net/distributions/php-${PHP_VERSION}.tar.gz"
    echo "${PHP_SHA256} */usr/src/php.tar.gz" | sha256sum -c -
    tar xzf /usr/src/php.tar.gz --strip-components=1 -C /usr/src/php
    cd /usr/src/php

    case "${PHP_BASE}" in
        7.3|7.4|8.0)
            if [ -d /patches ]; then
                for patch_file in /patches/php${PHP_BASE/./}-*.patch /patches/php${PHP_BASE}-*.patch; do
                    [ -f "${patch_file}" ] || continue
                    echo "Applying ${patch_file} for PHP ${PHP_BASE}"
                    patch -p1 < "${patch_file}" || exit 1
                done
            fi
        ;;
    esac

    pic_flag="--with-pic"
    if [ "${PHP_BASE}" = "8.6" ]; then pic_flag="--enable-pic"; fi

    build_triplet=""
    if [ "${DISTRO}" = "alpine" ]; then build_triplet="--build=$(uname -m)-alpine-linux-musl"; fi
    ./configure \
        ${build_triplet} \
        --prefix=/usr/local \
        --sysconfdir="${php_sysconfdir}" \
        --with-config-file-path="${php_sysconfdir}" \
        --with-config-file-scan-dir="${php_sysconfdir}/conf.d" \
        --disable-all \
        --enable-option-checking=fatal \
        ${pic_flag} \
        --enable-mysqlnd \
        --with-password-argon2 \
        --with-libxml \
        ${PHP_BUNDLED_CONFIGURE} \
        --enable-cli \
        --disable-cgi \
        --disable-phpdbg \
        --enable-fpm \
        --with-fpm-user=php \
        --with-fpm-group=www-data \
        --with-pear

    make -j"$(nproc)"
    make install
    cp php.ini-development "${php_sysconfdir}/php.ini"
    cp php.ini-production "${php_sysconfdir}/php.ini.production"

    mkdir -p "${php_sysconfdir}/conf.available" "${php_sysconfdir}/conf.d"
    for entry in ${PHP_MODULE_INI}; do
        module="${entry%%=*}"
        rest="${entry#*=}"
        ini_type="${rest%%=*}"
        priority="${rest##*=}"
        printf ';priority=%s\n%s=%s.so\n' "${priority}" "${ini_type}" "${module}" \
            > "${php_sysconfdir}/conf.available/${module}.ini"
        ln -sf "${php_sysconfdir}/conf.available/${module}.ini" \
            "${php_sysconfdir}/conf.d/${priority}-${module}.ini"
    done
    if [ ! -f "${php_sysconfdir}/conf.available/opcache.ini" ]; then
        printf ';priority=10\nopcache.enable=1\n' > "${php_sysconfdir}/conf.available/opcache.ini"
        ln -sf "${php_sysconfdir}/conf.available/opcache.ini" "${php_sysconfdir}/conf.d/10-opcache.ini"
    fi

    if [ -n "${PHP_PECL_INSTALLS}" ]; then
        pecl update-channels || true

        pecl_configure_for() {
            case "$1" in
                imap) echo "--with-kerberos --with-imap-ssl" ;;
            esac
        }

        build_pecl_from_url() {
            local url="$1"
            local name="$2"
            local configure_args
            configure_args="$(pecl_configure_for "${name}")"
            (
                set -e
                _srcdir="$(mktemp -d /tmp/pecl-src.XXXXXX)"
                trap 'rm -rf "${_srcdir}"' EXIT
                nfx fetch -o "${_srcdir}/ext.tgz" "${url}"
                tar xzf "${_srcdir}/ext.tgz" -C "${_srcdir}" --strip-components=1
                cd "${_srcdir}"
                phpize
                ./configure ${configure_args}
                make -j"$(nproc)"
                make install
            )
        }

        github_url_for() {
            case "$1" in
                apcu-*)       echo "https://codeload.github.com/krakjoe/apcu/tar.gz/refs/tags/v${1#apcu-}" ;;
                igbinary-*)   echo "https://codeload.github.com/igbinary/igbinary/tar.gz/refs/tags/${1#igbinary-}" ;;
                msgpack-*)    echo "https://codeload.github.com/msgpack/msgpack-php/tar.gz/refs/tags/v${1#msgpack-}" ;;
                redis-*)      echo "https://codeload.github.com/phpredis/phpredis/tar.gz/refs/tags/${1#redis-}" ;;
                memcached-*)  echo "https://codeload.github.com/php-memcached-dev/php-memcached/tar.gz/refs/tags/v${1#memcached-}" ;;
                imagick-*)    echo "https://codeload.github.com/Imagick/imagick/tar.gz/refs/tags/${1#imagick-}" ;;
                imap-*)       echo "https://codeload.github.com/php/pecl-mail-imap/tar.gz/refs/tags/${1#imap-}" ;;
                *) return 1 ;;
            esac
        }

        for install in ${PHP_PECL_INSTALLS}; do
            name="${install%%=*}"
            pkg="${install#*=}"
            case "${pkg}" in
                *://*)
                    configure_args="$(pecl_configure_for "${name}")"
                    attempt=0
                    until (
                        set -e
                        _srcdir="$(mktemp -d /tmp/pecl-src.XXXXXX)"
                        trap 'rm -rf "${_srcdir}"' EXIT
                        nfx fetch -o "${_srcdir}/ext.tgz" "${pkg}"
                        tar xzf "${_srcdir}/ext.tgz" -C "${_srcdir}" --strip-components=1
                        cd "${_srcdir}"
                        phpize
                        ./configure ${configure_args}
                        make -j"$(nproc)"
                        make install
                    ); do
                        attempt=$((attempt + 1))
                        if [ "${attempt}" -ge 3 ]; then
                            echo "source build failed for ${pkg} after ${attempt} attempts" >&2
                            exit 1
                        fi
                        echo "source build retry ${attempt} for ${pkg}..."
                        sleep 10
                    done
                    ;;
                *)
                    attempt=0
                    until pecl install "${pkg}" </dev/null \
                       || pecl install "https://pecl.php.net/get/${pkg}.tgz" </dev/null \
                       || { _gh_url="$(github_url_for "${pkg}")" && [ -n "${_gh_url}" ] && build_pecl_from_url "${_gh_url}" "${name}"; }; do
                        attempt=$((attempt + 1))
                        if [ "${attempt}" -ge 3 ]; then
                            echo "pecl install failed for ${pkg} after ${attempt} attempts" >&2
                            exit 1
                        fi
                        echo "pecl install retry ${attempt} for ${pkg}..."
                        sleep 10
                    done
                    ;;
            esac
        done
    fi

    php --version
    php -m
    php-fpm -v
    nfx fetch --timeout 10m -o /usr/local/bin/composer \
        https://getcomposer.org/download/latest-stable/composer.phar
    chmod 0755 /usr/local/bin/composer

    find /usr/local -type f -name '*.so' -exec strip --strip-all {} + 2>/dev/null || true
    find /usr/local -type f -perm /0111 -exec strip --strip-all {} + 2>/dev/null || true
    find /usr/local -depth -type d \( -name test -o -name tests \) -exec rm -rf {} + 2>/dev/null || true

    stage=/php-root
    mkdir -p "${stage}/usr/src/container" "${stage}/usr/sbin" "${stage}/etc"
    cp -a /usr/local "${stage}/usr/local"
    cp -a "${php_sysconfdir}" "${stage}/etc/"
    ln -sf /usr/local/sbin/php-fpm "${stage}/usr/sbin/php-fpm"
    ln -sf /usr/local/bin/php "${stage}/usr/sbin/php"
    ln -sf /usr/local/bin/phpize "${stage}/usr/sbin/phpize"
    ln -sf /usr/local/bin/pecl "${stage}/usr/sbin/pecl"
    printf '%s\n' ${PHP_RUN_DEPS_RESOLVED} > "${stage}/usr/src/container/php-runtime-deps"

    nfx package remove PHP_BUILD_DEPS
    nfx package cleanup
    rm -rf \
            /root/.composer \
            /root/.pearrc \
            /tmp/pear \
            /usr/src/php \
            /usr/src/php.tar.gz

SH

FROM ${BASE_IMAGE}

LABEL \
        org.opencontainers.image.title="Nginx PHP-FPM" \
        org.opencontainers.image.description="PHP Interpreter w/Web server" \
        org.opencontainers.image.url="https://hub.docker.com/r/nfrastack/nginx-php-fpm" \
        org.opencontainers.image.documentation="https://github.com/nfrastack/container-nginx-php-fpm/blob/main/README.md" \
        org.opencontainers.image.source="https://github.com/nfrastack/container-nginx-php-fpm.git" \
        org.opencontainers.image.authors="Nfrastack <code@nfrastack.com>" \
        org.opencontainers.image.vendor="Nfrastack <https://www.nfrastack.com>" \
        org.opencontainers.image.licenses="MIT"

ENV \
    IMAGE_NAME="nfrastack/nginx-php-fpm" \
    IMAGE_REPO_URL="https://github.com/nfrastack/container-nginx-php-fpm/"

COPY CHANGELOG.md LICENSE README.md build-rules /usr/src/container/
COPY rootfs /
COPY --from=php-builder /php-root/ /
COPY --from=php-tools-builder /nfrastack/php-tools /usr/local/bin/php-tools
COPY --from=php-builder /container/build/ /container/build/

RUN \
    --mount=type=bind,source=rootfs/container/data/php/modules.yaml,target=/run/php-modules.yaml,readonly <<'SH'
    set -ea
    ln -sf php-tools /usr/local/bin/php-plan
    ln -sf php-tools /usr/local/bin/php-ext
    PHP_RUN_DEPS_RESOLVED="$(tr '\n' ' ' < /usr/src/container/php-runtime-deps)"
    nfx package install ${PHP_RUN_DEPS_RESOLVED}
    nfx user add --uid 9000 --group www-data --groups www-data --home /var/cache/php-fpm php
    mkdir -p \
                /var/cache/php-fpm \
                /var/log/php-fpm
    chown php:www-data /var/cache/php-fpm /var/log/php-fpm
    nfx package cleanup
    mkdir -p /usr/src/container
    printf '%s\n' ${PHP_RUN_DEPS_RESOLVED} > /usr/src/container/php-runtime-deps
    rm -rf /var/cache/apk/*
    if [ -f /usr/src/container/sbom.json ]; then cp /usr/src/container/sbom.json /usr/src/container/sbom-parent.json; fi
    nfx build sbom snapshot --output /usr/src/container/sbom.json
SH
