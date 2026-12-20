#!/usr/bin/env bash
# Builds pgvector for an EDB (MSVC-built) PostgreSQL on Windows with MinGW-w64,
# for dev machines that have neither Docker nor the Windows SDK (so no MSVC
# extension builds). Docker and CI use the pgvector/pgvector image instead.
#
#   PGROOT=/c/Users/me/AppData/Local/kairos-dev/pgsql MINGW=/c/kdev/mingw64 scripts/build-pgvector-windows.sh
#
# Two incompatibilities between MinGW and an MSVC-built server are handled:
#  1. pg_bitutils.h only selects the function-pointer declaration of
#     pg_popcount64 when HAVE_X86_64_POPCNTQ is set, which MSVC builds set
#     implicitly. Without -DHAVE_X86_64_POPCNTQ, gcc treats the exported
#     *pointer* as a function, and the backend crashes (0xC0000409) on
#     CREATE EXTENSION. --disable-auto-import turns any such mismatch into a
#     link error instead of a runtime "32 bit pseudo relocation out of range".
#  2. port.h maps strtof to pg_strtof under MinGW, but the MSVC server does not
#     export it; a one-line shim forwards to the UCRT strtof.
# Verified with pgvector's own pg_regress suite (14/14) on PostgreSQL 18.
set -euo pipefail
PGVECTOR_VERSION="${PGVECTOR_VERSION:-v0.8.1}"
PGROOT="${PGROOT:?set PGROOT to the PostgreSQL install directory}"
MINGW="${MINGW:-/c/kdev/mingw64}"
WORK="${WORK:-/c/kdev/pgvector}"
export PATH="$MINGW/bin:$PATH"

[ -d "$WORK" ] || git clone --depth 1 --branch "$PGVECTOR_VERSION" https://github.com/pgvector/pgvector.git "$WORK"
cd "$WORK"
cat > mingw_shim.c <<'C'
#include <stdlib.h>
float pg_strtof(const char *nptr, char **endptr);
float pg_strtof(const char *nptr, char **endptr) { return strtof(nptr, endptr); }
C
PGM="$(cygpath -m "$PGROOT")"
gcc -O2 -march=x86-64-v2 -shared -std=gnu11 -DWIN32 -DHAVE_X86_64_POPCNTQ \
  -I"$PGM/include/server/port/win32" -I"$PGM/include/server" -I"$PGM/include" \
  src/*.c mingw_shim.c -L"$PGM/lib" -lpostgres -static-libgcc \
  -Wl,--disable-auto-import -Wl,--disable-runtime-pseudo-reloc -o vector.dll

EXTVERSION="$(sed -n 's/^EXTVERSION = //p' Makefile)"
cp vector.dll "$PGROOT/lib/"
cp vector.control "$PGROOT/share/extension/"
cp sql/vector.sql "$PGROOT/share/extension/vector--$EXTVERSION.sql"
cp sql/vector--*--*.sql "$PGROOT/share/extension/"
echo "installed pgvector $EXTVERSION into $PGROOT"
