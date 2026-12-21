#!/usr/bin/env bash
# Builds the spike APK with the bare SDK tools (no Gradle): javac -> d8 ->
# aapt2 link -> zipalign -> apksigner. Needs a JDK (17+) and, under
# $ANDROID_HOME, build-tools;35.0.0 and platforms;android-35.
set -euo pipefail
cd "$(dirname "$0")"

: "${ANDROID_HOME:?set ANDROID_HOME to the Android SDK directory}"
BT="$ANDROID_HOME/build-tools/35.0.0"
JAR="$ANDROID_HOME/platforms/android-35/android.jar"
OUT=build
rm -rf "$OUT" && mkdir -p "$OUT/classes" "$OUT/dex"

javac --release 17 -classpath "$JAR" -d "$OUT/classes" $(find src -name '*.java')
"$BT/d8" --min-api 26 --lib "$JAR" --output "$OUT/dex" $(find "$OUT/classes" -name '*.class')
"$BT/aapt2" compile --dir res -o "$OUT/res.zip"
"$BT/aapt2" link -I "$JAR" --debug-mode --manifest AndroidManifest.xml -o "$OUT/unsigned.apk" "$OUT/res.zip"
(cd "$OUT/dex" && zip -q ../unsigned.apk classes.dex)
"$BT/zipalign" -f 4 "$OUT/unsigned.apk" "$OUT/aligned.apk"

# A debug key of our own, generated once next to the script. The phone only
# accepts an update signed with the same key, so keep it.
KS=debug.keystore
if [ ! -f "$KS" ]; then
  keytool -genkeypair -keystore "$KS" -storepass android -keypass android \
    -alias spike -keyalg RSA -keysize 2048 -validity 10000 -dname CN=harness-spike
fi
"$BT/apksigner" sign --ks "$KS" --ks-pass pass:android --out harness-webui.apk "$OUT/aligned.apk"
echo "built $(pwd)/harness-webui.apk"
