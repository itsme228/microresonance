/**
 * Firmware update over Wi-Fi, pushed by the PC (no inbound port needed on the PC):
 *   GET  http://<board>/        status line
 *   POST http://<board>/update  firmware.bin, basic auth "mr:<OTA_PASSWORD>"
 * See scripts/ota_flash.sh. Header-only so emitter and receivers share it.
 */
#ifndef OTA_HTTP_H
#define OTA_HTTP_H

#include <Arduino.h>
#include <Update.h>
#include <WebServer.h>
#include <WiFi.h>

namespace ota {

inline WebServer& server() {
    static WebServer s(80);
    return s;
}

/**
 * Call from loop(). `status` describes the running firmware; `beforeUpdate`
 * (may be null) quiets the board before flash writes start.
 */
inline void service(const char* password, String (*status)(), void (*beforeUpdate)()) {
    static bool started = false;
    static const char* pass;
    static String (*statusFn)();
    static void (*quiet)();
    static bool authorized = false;
    if (!started) {
        if (WiFi.status() != WL_CONNECTED) return;
        pass = password;
        statusFn = status;
        quiet = beforeUpdate;
        server().on("/", HTTP_GET, []() { server().send(200, "text/plain", statusFn()); });
        server().on(
            "/update", HTTP_POST,
            []() {
                if (!authorized) return server().requestAuthentication();
                bool ok = !Update.hasError() && Update.isFinished();
                server().send(ok ? 200 : 500, "text/plain", ok ? "OK\n" : "FAILED\n");
                delay(300);
                ESP.restart();  // also after a failure: the old image is still active
            },
            []() {
                HTTPUpload& up = server().upload();
                if (up.status == UPLOAD_FILE_START) {
                    authorized = server().authenticate("mr", pass);
                    if (!authorized) return;
                    if (quiet) quiet();
                    Update.begin(UPDATE_SIZE_UNKNOWN);
                } else if (authorized && up.status == UPLOAD_FILE_WRITE) {
                    Update.write(up.buf, up.currentSize);
                } else if (authorized && up.status == UPLOAD_FILE_END) {
                    Update.end(true);
                } else if (authorized && up.status == UPLOAD_FILE_ABORTED) {
                    Update.abort();
                }
            });
        server().begin();
        started = true;
    }
    server().handleClient();
}

} // namespace ota

#endif
