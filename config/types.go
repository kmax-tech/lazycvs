package config

// Config is the top-level configuration for lazycvs.
type Config struct {
	CVS       CVSConfig       `toml:"cvs" json:"cvs"`
	UI        UIConfig        `toml:"ui" json:"ui"`
	Favorites FavoritesConfig `toml:"favorites" json:"favorites"`
	Ignore    IgnoreConfig    `toml:"ignore" json:"ignore"`
	Editor    EditorConfig    `toml:"editor" json:"editor"`
}

// CVSConfig holds CVS binary and execution settings.
type CVSConfig struct {
	Binary       string   `toml:"binary" json:"binary"`
	DefaultFlags []string `toml:"default_flags" json:"default_flags"`
	Timeout      int      `toml:"timeout" json:"timeout"`
	// DefaultPath is the working-copy directory to fall back to when the user
	// runs lazycvs without a path argument and the current working directory
	// has no CVS metadata. Supports a leading "~" for the home directory.
	DefaultPath string `toml:"default_path,omitempty" json:"default_path,omitempty"`
	// Root is the default CVSROOT for `lazycvs init` when $CVSROOT is unset.
	// e.g. ":pserver:user@host:/srv/cvsroot" or ":ext:user@host:/srv/cvsroot".
	Root string `toml:"root,omitempty" json:"root,omitempty"`
	// SSHKey, when set, makes `lazycvs init` export
	// CVS_RSH=ssh -i <SSHKey>` so :ext: connections use a specific key.
	// CVS interpolates CVS_RSH shell-style, so the path must NOT contain
	// whitespace — set CVS_RSH yourself for paths with spaces.
	SSHKey string `toml:"ssh_key,omitempty" json:"ssh_key,omitempty"`
	// HistoryDays is the time window for the `H` recent-changes view
	// (`cvs rlog -d ">now - HistoryDays"` on the dir under the cursor).
	// rlog reads every RCS file below that dir, so the window bounds
	// the answer, not the server's work.
	// 0 or unset means 7.
	HistoryDays int `toml:"history_days,omitempty" json:"history_days,omitempty"`
	// ExpectedEncoding is the text encoding the repo's files are supposed
	// to use: "latin1" (default — classic CVS) or "utf8". It only steers
	// the encoding warning flag in the file list; reading, writing, and
	// committing are never affected.
	ExpectedEncoding string `toml:"expected_encoding,omitempty" json:"expected_encoding,omitempty"`
}

// UIConfig holds layout sizes the TUI used to hard-code.
type UIConfig struct {
	// TreeWidth is the left panel's width in columns. 0 keeps the
	// automatic third-of-the-terminal rule (clamped 25–40), which is
	// what every version before this one did unconditionally — on a
	// 200-column terminal that left the tree at 40 while the file list
	// took 160.
	TreeWidth int `toml:"tree_width,omitempty" json:"tree_width,omitempty"`
	// ConsoleHeight is how tall the console panel is *when expanded*.
	// It collapses to a single line when it is neither focused nor
	// showing an unread error. 0 means 6.
	ConsoleHeight int `toml:"console_height,omitempty" json:"console_height,omitempty"`
}

// FavoritesConfig holds the list of favorite directories.
type FavoritesConfig struct {
	Dirs []FavoriteDir `toml:"dirs" json:"dirs"`
}

// FavoriteDir is a single favorited directory.
type FavoriteDir struct {
	Name  string `toml:"name" json:"name"`
	Path  string `toml:"path" json:"path"`
	Color string `toml:"color,omitempty" json:"color,omitempty"`
}

// IgnoreConfig holds ignore pattern settings.
type IgnoreConfig struct {
	GlobalPatterns []string `toml:"global_patterns" json:"global_patterns"`
	SyncCvsignore  bool     `toml:"sync_cvsignore" json:"sync_cvsignore"`
}

// EditorConfig holds external editor settings.
type EditorConfig struct {
	// 2-way diff tool — invoked by `E` (file vs HEAD, rev vs rev, etc.).
	DiffTool    string `toml:"diff_tool,omitempty" json:"diff_tool,omitempty"`
	DiffCommand string `toml:"diff_command,omitempty" json:"diff_command,omitempty"`
	// DiffTerminal / MergeTerminal force how the tool is launched: true →
	// suspend the TUI and hand it the terminal (curses tools), false →
	// detached in the background (GUI tools). Unset → inferred from the
	// binary name (vim/vimdiff/nvim count as terminal). Set it when using
	// a wrapper script or a terminal tool the inference doesn't know
	// (e.g. "hx", "emacs -nw").
	DiffTerminal *bool `toml:"diff_terminal,omitempty" json:"diff_terminal,omitempty"`
	// 3-way merge tool — invoked by `M` on conflict (`C`-status) files.
	// Templates can use $BASE (common ancestor), $LOCAL (your pre-merge
	// working copy), $REMOTE (the HEAD that conflicted), $MERGED (the on-disk
	// working file with conflict markers — most tools save back to here).
	MergeTool     string `toml:"merge_tool,omitempty" json:"merge_tool,omitempty"`
	MergeCommand  string `toml:"merge_command,omitempty" json:"merge_command,omitempty"`
	MergeTerminal *bool  `toml:"merge_terminal,omitempty" json:"merge_terminal,omitempty"`
	// Alternate opener — invoked by Ctrl-O on the file under the cursor and
	// launched detached (the TUI keeps running). A command template: $FILE is
	// replaced with the absolute path; without a $FILE placeholder the path is
	// appended. E.g. "emacsclient -n", "code --goto", "subl".
	AltOpen string `toml:"alt_open,omitempty" json:"alt_open,omitempty"`
}
