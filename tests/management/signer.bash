# Source inside the isolated fixture. Build only the #263 test signer.
git -C "$src" rev-parse "$pin^{commit}"
mkdir "$ZA39_BIN/source"
git -C "$src" archive "$pin" | tar xf - -C "$ZA39_BIN/source"
src="$ZA39_BIN/source"
python3 tests/management/testdata/collab_overlay.py "$ZA39_BIN"
(cd -P "$src" && go build -mod=readonly -overlay="$ZA39_BIN/overlay.json" -o "$ZA39_BIN/signer" ./cmd/oit)
