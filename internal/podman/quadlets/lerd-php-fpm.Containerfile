FROM docker.io/library/composer:latest AS composer-bin

# Builder stage: compile every PHP extension so the build toolchain
# never lands in the final image. .so files and configs travel into
# the runtime stage via COPY at the bottom.
FROM docker.io/library/php:{{.Version}}-fpm-alpine AS builder

# PECL is deprecated in favour of PIE, which builds the extension from its
# GitHub source, so PIE goes first wherever it runs (PHP 8.1+). pecl stays as
# the fallback and for older versions; 8.6 has no pecl, so it fetches the tarball.
RUN printf '%s\n' \
      '#!/bin/sh' \
      'spec="$1"' \
      'from_pie() {' \
      '  case "$spec" in' \
      '    xdebug) pkg=xdebug/xdebug ;;' \
      '    pcov) pkg=pecl/pcov ;;' \
      '    redis) pkg=phpredis/phpredis ;;' \
      '    imagick) pkg=imagick/imagick ;;' \
      '    # Packagist only has release candidates of igbinary, which PIE skips unless asked.' \
      '    igbinary) pkg="igbinary/igbinary:^3.2@RC" ;;' \
      '    mongodb) pkg=mongodb/mongodb-extension ;;' \
      '    *) echo "no PIE package known for $spec" >&2; return 1 ;;' \
      '  esac' \
      '  if [ ! -f /usr/local/bin/pie ]; then' \
      '    wget -qO /tmp/pie.phar https://github.com/php/pie/releases/download/1.5.2/pie.phar && echo "fe70c59738cf56ec00a818cf9cb9593da171aac86f5f1f859995b8839dfd2cc7  /tmp/pie.phar" | sha256sum -c - && mv /tmp/pie.phar /usr/local/bin/pie || return 1' \
      '  fi' \
      '  php /usr/local/bin/pie install --skip-enable-extension "$pkg"' \
      '}' \
      '# pecl.php.net serves gzipped metadata from its CDN, which the pecl in older' \
      '# images cannot parse, so a failed pecl install builds from the release tarball.' \
      'from_pecl() {' \
      '  command -v pecl >/dev/null 2>&1 && yes "" | pecl install "$spec" && return 0' \
      '  dir=$(mktemp -d)' \
      '  wget -qO- "https://pecl.php.net/get/$spec" | tar xz -C "$dir" && (cd "$dir"/*/ && phpize && ./configure && make -j"$(nproc)" && make install)' \
      '  rc=$?; rm -rf "$dir"; return $rc' \
      '}' \
      'if [ "$(php -r "echo PHP_VERSION_ID;")" -ge 80100 ]; then' \
      '  from_pie && exit 0' \
      '  echo "PIE could not install $spec, falling back to pecl" >&2' \
      'fi' \
      'from_pecl' \
    > /usr/local/bin/lerd-pecl-install \
    && chmod +x /usr/local/bin/lerd-pecl-install

RUN apk update && apk add --no-cache \
        autoconf \
        make \
        g++ \
        git \
        linux-headers \
        curl-dev \
        libzip-dev \
        libpng-dev \
        libjpeg-turbo-dev \
        freetype-dev \
        libwebp-dev \
        icu-dev \
        oniguruma-dev \
        libxml2-dev \
        postgresql-dev \
        unixodbc-dev \
        imagemagick-dev \
        gmp-dev \
        bzip2-dev \
        openldap-dev \
        openssl-dev \
        sqlite-dev \
        libxslt-dev \
        zlib-dev \
    && PHP_ID="$(php -r 'echo PHP_VERSION_ID;')" \
    && if [ "$PHP_ID" -lt 70400 ]; then \
           docker-php-ext-configure gd --with-freetype-dir=/usr --with-jpeg-dir=/usr --with-png-dir=/usr --with-webp-dir=/usr; \
       else \
           docker-php-ext-configure gd --with-freetype --with-jpeg --with-webp; \
       fi \
    # ext/ftp drops FTPS unless OpenSSL is configured, and a phpize build never
    # sets PHP_OPENSSL, so ftp_ssl_connect goes missing (#1576). 8.4 renamed the
    # opt-in flag from --with-openssl-dir to --with-ftp-ssl.
    && if [ "$PHP_ID" -lt 80400 ]; then \
           docker-php-ext-configure ftp --with-openssl-dir=/usr; \
       else \
           docker-php-ext-configure ftp --with-ftp-ssl; \
       fi \
    # pdo_odbc defaults to the IBM DB2 backend and fails the build; unixODBC has
    # to be named. This is what makes an odbc: DSN work once a vendor driver is
    # registered in /etc/odbcinst.ini.
    && docker-php-ext-configure pdo_odbc --with-pdo-odbc=unixODBC,/usr \
    && docker-php-ext-install -j$(nproc) \
        curl \
        pdo_mysql \
        pdo_pgsql \
        pdo_odbc \
        bcmath \
        mbstring \
        xml \
        zip \
        gd \
        intl \
        pcntl \
        exif \
        ftp \
        sockets \
        gmp \
        bz2 \
        calendar \
        dba \
        ldap \
        mysqli \
        soap \
        shmop \
        sysvmsg \
        sysvsem \
        sysvshm \
        xsl \
    && (docker-php-ext-enable opcache || true) \
    && if [ "$PHP_ID" -lt 70400 ]; then REDIS_PKG=redis-5.3.7; else REDIS_PKG=redis; fi \
    && { (lerd-pecl-install "$REDIS_PKG" && docker-php-ext-enable redis) \
         || (git clone --depth 1 https://github.com/phpredis/phpredis /tmp/phpredis \
             && cd /tmp/phpredis && phpize && ./configure && make -j$(nproc) && make install \
             && docker-php-ext-enable redis \
             && rm -rf /tmp/phpredis) \
         || true; } \
    && { (lerd-pecl-install imagick && docker-php-ext-enable imagick) \
         || (git clone --depth 1 https://github.com/Imagick/imagick /tmp/imagick \
             && cd /tmp/imagick && phpize && ./configure && make -j$(nproc) && make install \
             && docker-php-ext-enable imagick \
             && rm -rf /tmp/imagick) \
         || true; } \
    && { (lerd-pecl-install igbinary && docker-php-ext-enable igbinary) || true; } \
    && { (lerd-pecl-install mongodb && docker-php-ext-enable mongodb) || true; } \
    && { (lerd-pecl-install pcov && docker-php-ext-enable pcov) || true; } \
    && { (git clone --depth 1 --branch release/latest https://github.com/NoiseByNorthwest/php-spx /tmp/php-spx \
          && cd /tmp/php-spx && phpize && ./configure && make -j$(nproc) && make install \
          && docker-php-ext-enable spx) || true; } \
    && mkdir -p /usr/local/share/misc/php-spx/assets/web-ui \
    && rm -rf /tmp/php-spx /tmp/pear /var/cache/apk/*

# ext/odbc (odbc_* functions, odbc.defaultlrl/defaultbinmode) needs a pass of its
# own: built statically, every --with-<backend> defaults to on, so configure stops
# at the first backend it cannot find. Neutering PHP_ALWAYS_SHARED leaves only the
# unixODBC backend asked for here (docker-library/php#103).
RUN set -eux; \
    docker-php-source extract; \
    { echo 'AC_DEFUN([PHP_ALWAYS_SHARED],[])'; echo; cat /usr/src/php/ext/odbc/config.m4; } > /tmp/odbc-config.m4; \
    mv /tmp/odbc-config.m4 /usr/src/php/ext/odbc/config.m4; \
    docker-php-ext-configure odbc --with-unixODBC=shared,/usr; \
    docker-php-ext-install -j"$(nproc)" odbc; \
    docker-php-source delete; \
    rm -rf /var/cache/apk/*

# Xdebug compiled in the builder too. Legacy PHP needs older xdebug majors.
RUN PHPVER="$(php -r 'echo PHP_MAJOR_VERSION,".",PHP_MINOR_VERSION;')" \
    && case "$PHPVER" in \
        7.2) XDEBUG_PKG="xdebug-3.1.6" ;; \
        7.4) XDEBUG_PKG="xdebug-3.1.6" ;; \
        8.0) XDEBUG_PKG="xdebug-3.3.2" ;; \
        *)   XDEBUG_PKG="xdebug" ;; \
    esac \
    && { (lerd-pecl-install "$XDEBUG_PKG" && docker-php-ext-enable xdebug) || true; } \
    && rm -rf /tmp/pear /var/cache/apk/*

# lerd_devtools: lerd's engine-level Debug-window capture (queries, mail, views,
# events, jobs, http). Compiled in the builder so its .so and the
# docker-php-ext-enable conf.d travel into the runtime stage via the
# COPY --from=builder below, like every other extension, so users pull it
# ready-built instead of compiling C on their own machine. The marker line
# hashes the extension source so any change to it drifts the image hash and
# rebuilds the base; TestDevtoolsSourceMarkerInSync keeps the marker honest.
# No-op at runtime on PHP < 8.0 (no zend_observer); the || true degrades a
# compile failure to "Debug window unavailable" rather than bricking the image.
# lerd_devtools-src-sha256: ae941f4a6cd6
COPY internal/podman/devtools /tmp/lerd-devtools
RUN { cd /tmp/lerd-devtools && phpize && ./configure --enable-lerd-devtools && make -j$(nproc) && make install && docker-php-ext-enable lerd_devtools; } || true; \
    rm -rf /tmp/lerd-devtools /var/cache/apk/*

# Project-defined custom extensions compile here while the toolchain
# is available. Their .so files travel through the COPY below.
{{.CustomExtensions}}

# ── Runtime stage ───────────────────────────────────────────────────────────
FROM docker.io/library/php:{{.Version}}-fpm-alpine

# Runtime libraries only, which PHP's extensions dlopen; gcompat + libstdc++ let
# unixODBC load a vendor ODBC driver. The upgrade brings Alpine's fixes to the
# packages upstream php already ships, which apk add never touches (#2333).
RUN apk update && apk upgrade --no-cache && apk add --no-cache \
        ghostscript \
        imagemagick \
        libgomp \
        ffmpeg \
        git \
        openssh-client \
        mysql-client \
        mariadb-connector-c \
        nodejs \
        npm \
        libzip \
        libpng \
        libjpeg-turbo \
        freetype \
        libwebp \
        icu-libs \
        oniguruma \
        libxml2 \
        libpq \
        unixodbc \
        gmp \
        bzip2 \
        libldap \
        sqlite-libs \
        libxslt \
        gcompat \
        libstdc++ \
    && rm -rf /var/cache/apk/*

# icu-data-full carries the full CLDR locale set for ext-intl (#332). Alpine
# 3.16+ ships it as a separate package; older bases fold the full data into
# icu-libs, so the package is absent there and the install is skipped.
RUN apk add --no-cache icu-data-full 2>/dev/null || true

# pg_dump/psql for framework commands like schema:dump. pg_dump refuses a newer
# server and each Alpine release carries different majors, so take the newest
# the index lists; picking by index keeps a failed download from downgrading.
RUN apk update -q \
    && pg=$(for v in 18 17 16 15 14; do apk search -qe postgresql${v}-client | grep -q . && echo $v && break; done) \
    && apk add --no-cache postgresql${pg}-client \
    && rm -rf /var/cache/apk/*

# Runtime system libs for user-configured custom extensions (e.g.
# imap needs c-client.so). Empty when no custom exts have apk deps.
{{.CustomExtensionsRuntime}}

# User-requested extra Alpine packages (lerd php:pkg). Empty until opted in.
{{.CustomPackages}}

# Compiled extensions + config from the builder stage; ~25 extensions
# plus xdebug + pecl modules without dragging autoconf/make/g++ across.
COPY --from=builder /usr/local/lib/php/extensions/ /usr/local/lib/php/extensions/
COPY --from=builder /usr/local/etc/php/conf.d/ /usr/local/etc/php/conf.d/

# The installer the builder used, so a user extension layered onto this image
# later builds the same way, from its release tarball where there is no pecl.
COPY --from=builder /usr/local/bin/lerd-pecl-install /usr/local/bin/lerd-pecl-install

# SPX profiler web UI assets (shipped as files, not embedded in the .so). The
# builder's mkdir -p guarantees this path exists even if the SPX build failed.
COPY --from=builder /usr/local/share/misc/php-spx/ /usr/local/share/misc/php-spx/

# MariaDB client (mysql-client) connecting to lerd MySQL uses self-signed
# certs; disable SSL verification so CLI tools (mysqldump, schema loading)
# work out of the box. mariadb-connector-c above ships the
# caching_sha2_password plugin MySQL 8.4+ authenticates root with.
RUN mkdir -p /etc/my.cnf.d && printf '[client]\nssl=0\n' > /etc/my.cnf.d/lerd-no-ssl.cnf

# Composer from the official image.
COPY --from=composer-bin /usr/bin/composer /usr/local/bin/composer

# xdebugctl — Xdebug's control-socket CLI (Xdebug >= 3.3). `lerd xdebug pause`
# uses it to break the IDE debugger into a running worker/CLI process on demand.
# Pinned by SHA-256; bump BOTH hashes when upstream updates the binary. A bad
# checksum fails the build (the binary changed under us); a network/arch miss is
# tolerated and just leaves the pause feature unavailable in that image.
RUN set -eu; \
    apk add --no-cache --virtual .xdbgctl-dl ca-certificates wget; \
    case "$(uname -m)" in \
      x86_64)  U="https://xdebug.org/files/binaries/xdebugctl";       S="dbfe72bdb4e23e2245305b14cce2931cc86db40061b830d15f801d1249c4d3c8" ;; \
      aarch64) U="https://xdebug.org/files/binaries/xdebugctl-arm64"; S="48543fb8aaae273c161efa05e07259cd49072a3ba0ad06669baa71b3f7f3ff32" ;; \
      *)       U="" ;; \
    esac; \
    if [ -n "$U" ]; then \
      if wget -qO /tmp/xdebugctl "$U"; then \
        echo "$S  /tmp/xdebugctl" | sha256sum -c -; \
        install -m 0755 /tmp/xdebugctl /usr/local/bin/xdebugctl; \
        rm -f /tmp/xdebugctl; \
      else \
        echo "WARN: xdebugctl download failed; 'lerd xdebug pause' disabled in this image"; \
      fi; \
    fi; \
    apk del .xdbgctl-dl

# Interactive shell for lerd shell. zsh/fzf exist on every alpine base;
# bat lands on 3.16+ and starship/eza/zoxide on 3.18+, so the optional
# tools install tolerantly and zshrc inits starship only when present.
RUN apk add --no-cache zsh fzf \
    && { apk add --no-cache bat 2>/dev/null || true; } \
    && { apk add --no-cache starship eza zoxide 2>/dev/null || true; } \
    && mkdir -p /etc/zsh /root/.zsh_state \
    && printf 'export EDITOR=vi\nexport PAGER=less\nexport HISTFILE=/root/.zsh_state/history\nexport HISTSIZE=10000\nexport SAVEHIST=10000\nsetopt INC_APPEND_HISTORY SHARE_HISTORY\nautoload -Uz compinit && compinit -u\nif command -v starship >/dev/null 2>&1; then\n  eval "$(starship init zsh)"\nfi\n' \
        > /etc/zsh/zshrc

# Override pool: run workers as root, log errors to stderr. The access log goes
# nowhere: docker.conf puts it on stderr, which journald stamps priority err, and
# nginx's lerd_access feed already records every request.
RUN printf '[www]\nuser=root\ngroup=root\ncatch_workers_output=yes\naccess.log=/dev/null\nphp_flag[display_errors]=off\nphp_admin_value[error_log]=/proc/self/fd/2\nphp_admin_flag[log_errors]=on\n' > /usr/local/etc/php-fpm.d/zz-lerd.conf

{{.MkcertCA}}
