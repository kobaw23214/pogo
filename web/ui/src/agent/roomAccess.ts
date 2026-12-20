import { ref } from "vue";

/**
 * Whether the conversation on screen is a group conversation the person is
 * only viewing. The conversation view sets it, the way it names the room for
 * workspace requests (setRoomContext); the panels beside the conversation
 * read it to leave out what a viewer would be refused (editing a file, the
 * Office editor) instead of offering it and failing. The server enforces the
 * rule either way.
 */
export const roomReadOnly = ref(false);

/**
 * Whether the conversation on screen is a group conversation. Its browser
 * belongs to the conversation, so the members all use the same one, signed-in
 * sites included (docs/group-chat.md); the browser panel says so before
 * anyone signs in to something of their own there.
 */
export const roomShared = ref(false);
