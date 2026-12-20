package sample.notes;

import java.time.Instant;

public record Note(String id, String text, Instant at) {
}
