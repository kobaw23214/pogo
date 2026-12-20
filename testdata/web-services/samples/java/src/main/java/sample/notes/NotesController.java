package sample.notes;

import java.io.IOException;
import java.util.List;
import java.util.Map;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.RestController;

@RestController
public class NotesController {

    private final NoteStore store;

    public NotesController(NoteStore store) {
        this.store = store;
    }

    public record NewNote(String text) {
    }

    @GetMapping("/api/notes")
    public Map<String, List<Note>> list() throws IOException {
        return Map.of("notes", store.list());
    }

    @PostMapping("/api/notes")
    public ResponseEntity<?> add(@RequestBody NewNote input) throws IOException {
        if (input.text() == null || input.text().isBlank()) {
            return ResponseEntity.badRequest().body(Map.of("error", "text is required"));
        }
        return ResponseEntity.status(HttpStatus.CREATED).body(store.add(input.text().strip()));
    }
}
