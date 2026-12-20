package sample.notes;

import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.time.Duration;
import java.util.HexFormat;
import java.util.Map;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.boot.web.servlet.context.ServletWebServerApplicationContext;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
import org.springframework.http.client.SimpleClientHttpRequestFactory;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;
import org.springframework.web.client.RestClient;
import org.springframework.web.client.RestClientException;

@RestController
public class InfoController {

    private final ServletWebServerApplicationContext server;
    private final String mode;
    private final String apiToken;

    public InfoController(ServletWebServerApplicationContext server,
                          @Value("${app.mode}") String mode,
                          @Value("${app.api-token}") String apiToken) {
        this.server = server;
        this.mode = mode;
        this.apiToken = apiToken;
    }

    @GetMapping("/health")
    public Map<String, String> health() {
        return Map.of("status", "ok");
    }

    @GetMapping("/api/info")
    public Map<String, Object> info() {
        return Map.of("app", "sample-java", "language", "java", "version", NotesApplication.VERSION,
                "mode", mode, "secret", secretDigest(apiToken));
    }

    /** Calls another endpoint of this same service over 127.0.0.1. */
    @GetMapping("/api/self")
    public ResponseEntity<Map<String, Object>> self() {
        SimpleClientHttpRequestFactory requests = new SimpleClientHttpRequestFactory();
        requests.setConnectTimeout(Duration.ofSeconds(3));
        requests.setReadTimeout(Duration.ofSeconds(3));
        String base = "http://127.0.0.1:" + server.getWebServer().getPort();
        try {
            Map<?, ?> info = RestClient.builder().baseUrl(base).requestFactory(requests).build()
                    .get().uri("/api/info").retrieve().body(Map.class);
            return ResponseEntity.ok(Map.of("ok", true, "version", String.valueOf(info.get("version"))));
        } catch (RestClientException e) {
            return ResponseEntity.status(HttpStatus.BAD_GATEWAY)
                    .body(Map.of("ok", false, "error", String.valueOf(e.getMessage())));
        }
    }

    /** Reports whether the secret arrived without revealing it. */
    static Map<String, Object> secretDigest(String value) {
        if (value == null || value.isEmpty()) {
            return Map.of("set", false);
        }
        try {
            byte[] sum = MessageDigest.getInstance("SHA-256").digest(value.getBytes(StandardCharsets.UTF_8));
            return Map.of("set", true, "sha256", HexFormat.of().formatHex(sum));
        } catch (NoSuchAlgorithmException e) {
            throw new IllegalStateException(e);
        }
    }
}
