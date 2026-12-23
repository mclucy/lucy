// Package help holds the user-facing description of every subcommand.
//
// One package owns the words so help promises are reviewed and edited
// against the whole help surface, and a command cannot drift its own
// description silently.
package help

const (
	AddShort = "Add packages"

	BisectShort       = "Find a problematic package with binary search"
	BisectStartShort  = "Start a binary-search session"
	BisectGoodShort   = "Mark current midpoint as good"
	BisectBadShort    = "Mark current midpoint as bad"
	BisectStatusShort = "Show the bisect session"
	BisectResetShort  = "Restore the original manifest and end the bisect session"

	CacheShort      = "Manage the network cache"
	CacheLsShort    = "List cache entries"
	CacheClearShort = "Clear all cache"

	CompileShort = "Compile a Fabric, Quilt, Forge, or NeoForge mod from a Git repository"
	CompileLong  = "Clone a Git repository into a temporary directory and compile a Forge, NeoForge, Fabric, or Quilt mod. Requires local Java toolchain. " +
		"Compilation executes repository build scripts and can download build " +
		"dependencies. Run this command only on the repository you trust."

	ConfigShort       = "Manage lucy's configurations"
	ConfigGetShort    = "Show a configuration value or the effective configuration"
	ConfigSetShort    = "Set a configuration value"
	ConfigCreateShort = "Create a commented configuration file"

	CreateShort = "Create a new server"
	CreateLong  = "Create a new server in a directory. The interactive form asks " +
		"where the server lives, its name, which software it runs, its Minecraft " +
		"and software versions, and whether to install it now. The server is " +
		"registered in the known-server list. Use --no-install to write only the " +
		"manifest and lock for a later lucy install."

	DeinitShort = "Remove lucy from the current server directory"
	DeinitLong  = "Delete lucy.yaml, lucy-lock.yaml, and the .lucy directory " +
		"from the current directory, including workspace configuration. Remove " +
		"the server from the known-server list. The server, its packages, " +
		"worlds, and configuration stay in place, so it keeps running without " +
		"lucy. Files that lucy installed become unmanaged."

	DocsShort     = "Read the documentation"
	DocsListShort = "List documentation pages"
	DocsGrepShort = "Search documentation pages"
	DocsGrepLong  = "Search embedded documentation pages. Patterns use Go regular " +
		"expressions unless --fixed-strings is set. Exit status is 0 when a line " +
		"matches, 1 when no line matches, and 2 on error."
	DocsReadShort = "Print documentation pages"

	ExportShort = "Export a server project or an installed server archive"
	ExportLong  = "Create a .lucy project with the manifest, lock and tracked files. " +
		"On import, lucy installs the locked server and packages. Choose zip or tar.gz " +
		"to bundle the installed server and packages instead.\n\n" +
		"Worlds are excluded by default. Stop the server before including a world. " +
		"Use lucy status to see world names. Worlds can contain private player data.\n\n" +
		"Use --dry-run --long to review the file list before sharing. Lucy warns about " +
		"possible secrets but cannot detect every one. Replacements and exclusions " +
		"affect only the archive, not your workspace."

	InfoShort = "Display information of a package"
	InfoLong  = "Pass a local .jar, .zip, .pyz, or .mcdr file or specify a " +
		"package identifier. When no registry is specified, all registries are queried"

	ImportShort = "Restore a .lucy project or import a server archive or modpack"
	ImportLong  = "Restore a local or remote .lucy project with its locked server, packages, " +
		"tracked files and any included worlds. Use --dry-run to inspect the archive index " +
		"and project documents without checking the file payloads or installing anything.\n\n" +
		"Also accepts a server archive, a direct archive URL, or a modpack on Modrinth or " +
		"CurseForge. Specify a modpack by identifier (modrinth:<slug>[@<version>], " +
		"curseforge:<slug-or-id>[@<file-id>]) or project page URL. Public releases include " +
		"a CurseForge API key. Set curseforge.api_key to override it or if your build has no key."

	InitShort = "Generate a manifest file for an existing server directory"

	InstallShort = "Sync the server with the manifest and lock"

	JavaShort     = "Show and choose the Java runtime of the server"
	JavaListShort = "List installed Java runtimes and the Java the server asks for"
	JavaUseShort  = "Declare a Java version or distribution"
	JavaUseLong   = "A version or --distribution pins the Java requirements in lucy.yaml. " +
		"auto returns that part to the default: the Java version that Mojang " +
		"recommends for the Minecraft version, from any distribution. " +
		"Without arguments, an interactive form asks for the version and distribution. " +
		"Run lucy config set java.home <home> to select a runtime on this machine."

	LeavesShort = "List packages with no dependencies"

	RemoveShort = "Remove packages"

	SearchShort = "Search for mods and plugins"

	ServerShort       = "Manage servers known to lucy"
	ServerListShort   = "List servers known to lucy"
	ServerForgetShort = "Remove a registered server whose directory is gone"
	ServerRenameShort = "Rename a server known to lucy"

	StatusShort = "Display basic information of the current server"

	StoreShort     = "Manage the global artifact store"
	StoreListShort = "List stored artifacts"
	StoreGCShort   = "Reclaim artifacts no registered server's lock references"

	TreeShort = "Show all packages and their dependencies"

	UpgradeShort = "Upgrade installed packages"
)
