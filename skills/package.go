package skills

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// PackageMetadata validates the required Agent Skills frontmatter for uploads.
// Discovery remains warning-tolerant; publishing a ZIP uses the strict format.
// directory is empty when SKILL.md is at the ZIP root, otherwise it is the
// single enclosing directory name from the archive, never a staging path.
func PackageMetadata(data []byte, directory string) (name, description string, err error) {
	if len(data) > 256<<10 || !utf8.Valid(data) {
		return "", "", errors.New("SKILL.md 必须为 UTF-8 文本，且不能超过 256 KiB")
	}
	fields, _ := parseFrontmatter(string(data))
	if fields == nil {
		return "", "", errors.New("SKILL.md 需要包含 name 和 description 的 YAML 前置信息")
	}
	name, description = fields["name"], fields["description"]
	if len(name) < 1 || len(name) > MaxNameLength || !nameRE.MatchString(name) ||
		strings.HasPrefix(name, "-") || strings.HasSuffix(name, "-") || strings.Contains(name, "--") {
		return "", "", errors.New("技能名称必须为 1–64 个小写字母、数字或连字符，且不能以连字符开头、结尾或包含连续连字符")
	}
	if directory != "" && directory != name {
		return "", "", fmt.Errorf("技能目录 %q 必须与 SKILL.md 中的名称 %q 一致", directory, name)
	}
	if strings.TrimSpace(description) == "" || utf8.RuneCountInString(description) > MaxDescriptionLength {
		return "", "", errors.New("技能的 description 必须包含 1–1024 个字符")
	}
	if compatibility, exists := fields["compatibility"]; exists && (strings.TrimSpace(compatibility) == "" || utf8.RuneCountInString(compatibility) > 500) {
		return "", "", errors.New("技能的 compatibility 如有填写，必须包含 1–500 个字符")
	}
	return name, description, nil
}
