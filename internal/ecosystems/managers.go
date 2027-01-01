package ecosystems

// Managers lists every package manager that dircue recognizes by its own
// manifest. Dedicated entries come first.
var Managers = []Manager{
	{ID: "npm", Name: "npm", Languages: []string{"JavaScript", "TypeScript"}, Manifests: []string{"package.json"}, Locks: locks("package-lock.json", "npm-shrinkwrap.json"), Support: Default, Dedicated: true},
	{ID: "yarn", Name: "Yarn", Languages: []string{"JavaScript", "TypeScript"}, Manifests: []string{"package.json"}, Locks: locks("yarn.lock"), Support: Default, Dedicated: true, Note: "Classic and modern releases."},
	{ID: "pnpm", Name: "pnpm", Languages: []string{"JavaScript", "TypeScript"}, Manifests: []string{"package.json", "pnpm-workspace.yaml"}, Locks: locks("pnpm-lock.yaml"), Support: Default, Dedicated: true},
	{ID: "bun", Name: "Bun", Languages: []string{"JavaScript", "TypeScript"}, Manifests: []string{"package.json"}, Locks: locks("bun.lock", "bun.lockb"), Support: Default, Dedicated: true},
	{ID: "rush", Name: "Rush", Ecosystem: "npm", Languages: []string{"JavaScript", "TypeScript"}, Manifests: []string{"rush.json"}, Locks: locks("common/config/rush/pnpm-lock.yaml", "common/config/rush/npm-shrinkwrap.json", "common/config/rush/yarn.lock"), Support: Default, Dedicated: true, Note: "Projects listed in `rush.json` share one lockfile."},
	{ID: "maven", Name: "Maven", Languages: []string{"Java", "Kotlin", "Scala", "Groovy"}, Manifests: []string{"pom.xml"}, Support: None, Dedicated: true},
	{ID: "gradle", Name: "Gradle", Languages: []string{"Java", "Kotlin", "Groovy", "Scala", "Android"}, Manifests: []string{"settings.gradle", "settings.gradle.kts", "build.gradle", "build.gradle.kts"}, Locks: locks("gradle.lockfile", "buildscript-gradle.lockfile", "settings-gradle.lockfile", "gradle/dependency-locks/*.lockfile"), Support: OptIn, Dedicated: true},
	{ID: "sbt", Name: "sbt", Languages: []string{"Scala"}, Manifests: []string{"build.sbt"}, Support: None, Dedicated: true},
	{ID: "nuget", Name: "NuGet", Languages: []string{"C#", "F#", "Visual Basic .NET"}, Manifests: []string{"*.csproj", "*.fsproj", "*.vbproj", "packages.config"}, Locks: locks("packages.lock.json", "packages.{stem}.lock.json"), Support: OptIn, Dedicated: true, Note: "The [project inventory](PROJECTS.md) lists `.sqlproj`, `.wixproj` and `.vcxproj` files, but they do not become units. A `packages.config` or lockfile next to one appears under `unassigned`."},
	{ID: "go", Name: "Go modules", Languages: []string{"Go"}, Manifests: []string{"go.mod", "go.work"}, Support: None, Dedicated: true, Note: "`go.sum` lists checksums and is reported with the role `checksum`."},
	{ID: "cargo", Name: "Cargo", Languages: []string{"Rust"}, Manifests: []string{"Cargo.toml"}, Locks: locks("Cargo.lock"), Support: Default, Dedicated: true},
	{ID: "pip", Name: "pip", Ecosystem: "python", Languages: []string{"Python"}, Manifests: []string{"requirements*.txt", "requirements*.in", "constraints*.txt", "requirements/*.txt"}, Support: None, Dedicated: true, Note: "A fully pinned file can serve as a lockfile, but its content does not show that it is complete."},
	{ID: "uv", Name: "uv", Ecosystem: "python", Languages: []string{"Python"}, Manifests: []string{"pyproject.toml"}, Locks: locks("uv.lock"), Support: Default, Dedicated: true},
	{ID: "poetry", Name: "Poetry", Ecosystem: "python", Languages: []string{"Python"}, Manifests: []string{"pyproject.toml"}, Locks: locks("poetry.lock"), Support: Default, Dedicated: true},
	{ID: "pdm", Name: "PDM", Ecosystem: "python", Languages: []string{"Python"}, Manifests: []string{"pyproject.toml"}, Locks: locks("pdm.lock", "pylock.toml"), Support: Default, Dedicated: true},
	{ID: "pipenv", Name: "Pipenv", Ecosystem: "python", Languages: []string{"Python"}, Manifests: []string{"Pipfile"}, Locks: locks("Pipfile.lock", "pylock.toml", "pylock.*.toml"), Support: Default, Dedicated: true},
	{ID: "rye", Name: "Rye", Ecosystem: "python", Languages: []string{"Python"}, Manifests: []string{"pyproject.toml"}, Locks: locks("requirements.lock", "requirements-dev.lock"), Support: Default, Dedicated: true},
	{ID: "pyproject", Name: "Other pyproject.toml tools", Ecosystem: "python", Languages: []string{"Python"}, Manifests: []string{"pyproject.toml", "setup.py", "setup.cfg"}, Locks: locks("pylock.toml", "pylock.*.toml"), Support: Unknown, Dedicated: true, Note: "Hatch, Flit, Setuptools and others. The manifest does not name the tool that would write a lockfile."},
	{ID: "bundler", Name: "Bundler", Ecosystem: "ruby", Languages: []string{"Ruby"}, Manifests: []string{"Gemfile", "gems.rb"}, Locks: locks("Gemfile.lock", "gems.locked"), Support: Default, Dedicated: true},
	{ID: "rubygems", Name: "RubyGems", Ecosystem: "ruby", Languages: []string{"Ruby"}, Manifests: []string{"*.gemspec"}, Support: None, Dedicated: true},
	{ID: "composer", Name: "Composer", Languages: []string{"PHP"}, Manifests: []string{"composer.json"}, Locks: locks("composer.lock"), Support: Default, Dedicated: true},
	{ID: "pub", Name: "Pub", Languages: []string{"Dart", "Flutter"}, Manifests: []string{"pubspec.yaml"}, Locks: locks("pubspec.lock"), Support: Default, Dedicated: true},
	{ID: "swift", Name: "Swift Package Manager", Languages: []string{"Swift", "Objective-C"}, Manifests: []string{"Package.swift"}, Locks: locks("Package.resolved"), Support: Default, Dedicated: true},
	{ID: "mix", Name: "Mix", Languages: []string{"Elixir"}, Manifests: []string{"mix.exs"}, Locks: locks("mix.lock"), Support: Default, Dedicated: true},
	{ID: "terraform", Name: "Terraform and OpenTofu", Languages: []string{"HCL"}, Manifests: []string{"*.tf", "*.tf.json", "*.tofu", "*.tofu.json"}, Locks: locks(".terraform.lock.hcl"), Support: Default, Dedicated: true, Note: "Only a root module has a lockfile."},
	{ID: "helm", Name: "Helm", Languages: []string{"YAML"}, Manifests: []string{"Chart.yaml", "requirements.yaml"}, Locks: locks("Chart.lock", "requirements.lock"), Support: Default, Dedicated: true},
	{ID: "dbt", Name: "dbt", Languages: []string{"SQL"}, Manifests: []string{"dbt_project.yml", "packages.yml", "dependencies.yml"}, Locks: locks("package-lock.yml"), Support: Default, Dedicated: true},
	{ID: "flyway", Name: "Flyway", Languages: []string{"SQL"}, Manifests: []string{"flyway.conf"}, Support: None, Dedicated: true, Note: "Migration inputs, not packages."},
	{ID: "liquibase", Name: "Liquibase", Languages: []string{"SQL"}, Manifests: []string{"liquibase.properties"}, Support: None, Dedicated: true, Note: "Migration inputs, not packages."},

	// JavaScript and web
	{ID: "deno", Name: "Deno", Languages: []string{"JavaScript", "TypeScript"}, Manifests: []string{"deno.json", "deno.jsonc"}, Locks: locks("deno.lock"), Support: Default, Format: JSONC, Keys: []string{"imports", "scopes"}, Open: true, Remote: line(`^(npm:|jsr:|https?:)`), Settings: []Setting{{Key: "lock"}}},
	{ID: "bower", Name: "Bower", Languages: []string{"JavaScript"}, Manifests: []string{"bower.json"}, Support: None, Format: JSON, Keys: []string{"dependencies", "devDependencies"}},
	{ID: "meteor", Name: "Meteor", Languages: []string{"JavaScript"}, Manifests: []string{".meteor/packages"}, Locks: []Lock{{Path: "versions", Expected: true, Generic: true}}, Support: Default, Format: Lines, Declares: line(`^[a-z0-9][A-Za-z0-9_.-]*(:[A-Za-z0-9_.-]+)?(@\S+)?[ \t]*$`), Syntax: hashText, Single: true},

	// JVM
	{ID: "ivy", Name: "Apache Ivy", Languages: []string{"Java"}, Manifests: []string{"ivy.xml"}, Support: None, Format: Program, Declares: line(`<dependency\s`), Syntax: xml},
	{ID: "leiningen", Name: "Leiningen", Languages: []string{"Clojure"}, Manifests: []string{"project.clj"}, Support: None, Format: Program, Declares: line(`:dependencies\s*\[\s*\[`), Syntax: clojure},
	{ID: "clojure-deps", Name: "Clojure CLI and Babashka", Languages: []string{"Clojure"}, Manifests: []string{"deps.edn", "bb.edn"}, Support: None, Format: Program, Declares: line(`:(extra-)?deps\s*\{\s*[^}\s]`), Syntax: clojure},
	{ID: "bazel", Name: "Bazel modules", Languages: []string{"Starlark"}, Manifests: []string{"MODULE.bazel"}, Locks: []Lock{{Path: "MODULE.bazel.lock", Expected: true}, {Path: "maven_install.json", Partial: true}}, Support: Default, Format: Program, Declares: line(`^\s*bazel_dep\s*\(`), Syntax: Python, Settings: []Setting{{File: ".bazelrc", Applies: bazelLockOff, Off: true}}, Single: true},
	{ID: "bazel-workspace", Name: "Bazel WORKSPACE", Languages: []string{"Starlark"}, Manifests: []string{"WORKSPACE", "WORKSPACE.bazel"}, Locks: []Lock{{Path: "maven_install.json", Partial: true}}, Support: None, Format: Program, Declares: line(`^\s*(http_archive|git_repository|maven_install)\s*\(`), Syntax: Python, Confirm: line(`^([a-z_][a-z0-9_.]*|(workspace|load|http_archive|git_repository|local_repository|maven_install)[ \t]+)\(`), ConfirmBlank: true},

	// .NET
	{ID: "paket", Name: "Paket", Languages: []string{"C#", "F#"}, Manifests: []string{"paket.dependencies"}, Locks: locks("paket.lock"), Support: Default, Format: Lines, Declares: line(`^\s*(nuget|github|git|gist|http|clitool)\s+\S`), Syntax: slashText, Single: true},

	// C, C++ and embedded
	{ID: "conan", Name: "Conan", Languages: []string{"C", "C++"}, Manifests: []string{"conanfile.txt", "conanfile.py"}, Locks: locks("conan.lock"), Support: OptIn, Format: Program, Declares: line(`^\s*((tool_|build_|test_|python_)?requires\s*=\s*[(\[\s]*f?["']|self\.(tool_|test_|build_)?requires\s*\(\s*f?["']|[A-Za-z0-9_.+-]+/[^\s@]*[0-9])`), Syntax: Python, Syntaxes: map[string]*Syntax{"conanfile.txt": hashText}},
	{ID: "vcpkg", Name: "vcpkg", Languages: []string{"C", "C++"}, Manifests: []string{"vcpkg.json"}, Support: None, Format: JSON, Keys: []string{"dependencies"}, Note: "A baseline commit selects versions."},

	// Environments and system packages
	{ID: "conda", Name: "Conda and Mamba", Languages: []string{"Python", "R", "C++"}, Manifests: []string{"environment.yml", "environment.yaml", "environment-*.yml", "environment-*.yaml", "environment_*.yml", "environment_*.yaml"}, Locks: locks("conda-lock.yml", "conda-lock.yaml", "{stem}.conda-lock.yml"), Support: OptIn, Format: YAML, Keys: []string{"dependencies"}, ConfirmKeys: []string{"dependencies"}, Fields: []string{"pip"}, ConfirmEntries: true, Confirm: line(`^["']?dependencies["']?\s*:`), PerFile: true, Unless: []string{"pixi"}, Single: true, Note: "Lockfiles come from the separate `conda-lock` tool."},
	{ID: "pixi", Name: "Pixi", Languages: []string{"Python", "C++", "R", "Rust"}, Manifests: []string{"pixi.toml"}, Locks: locks("pixi.lock"), Support: Default, Format: TOML, Keys: pixiKeys(), Note: "Also read from `[tool.pixi]` in `pyproject.toml`."},
	{ID: "spack", Name: "Spack", Languages: []string{"C", "C++", "Fortran", "Python"}, Manifests: []string{"spack.yaml"}, Locks: locks("spack.lock"), Support: Default, Format: YAML, Keys: []string{"spack.specs"}, Fields: []string{"matrix"}, ConfirmKeys: []string{"spack"}, Confirm: line(`^["']?spack["']?\s*:`), Single: true},
	{ID: "nix", Name: "Nix flakes", Languages: []string{"Nix"}, Manifests: []string{"flake.nix"}, Locks: locks("flake.lock"), Support: Default, Format: Program, Declares: line(`^\s*(inputs\s*\.\s*[A-Za-z_"]|inputs\s*=\s*\{\s*[A-Za-z_"]|[A-Za-z0-9_-]+\.url\s*=)`), Syntax: nix, Single: true},

	// Apple platforms
	{ID: "cocoapods", Name: "CocoaPods", Languages: []string{"Swift", "Objective-C"}, Manifests: []string{"Podfile"}, Locks: locks("Podfile.lock"), Support: Default, Format: Program, Declares: line(`^\s*pod\s*\(?\s*["']`), Syntax: Ruby, Single: true},
	{ID: "carthage", Name: "Carthage", Languages: []string{"Swift", "Objective-C"}, Manifests: []string{"Cartfile", "Cartfile.private"}, Locks: locks("Cartfile.resolved"), Support: Default, Format: Lines, Declares: line(`^\s*(github|git|binary)\s+"`), Syntax: hashText, Single: true},

	// R, Julia and scientific languages
	{ID: "r", Name: "R packages with renv, packrat or pak", Languages: []string{"R"}, Manifests: []string{"DESCRIPTION"}, Locks: []Lock{{Path: "renv.lock", Expected: true}, {Path: "packrat/packrat.lock"}, {Path: "pkg.lock", Generic: true}}, Support: OptIn, Format: Lines, Declares: line(`^(Imports|Depends|LinkingTo|Suggests)[ \t]*:([ \t]|\n[ \t]+)*(R([ \t]|\n[ \t]+)*(\([^)]*\))?([ \t]|\n[ \t]+)*,([ \t]|\n[ \t]+)*)?([A-QS-Za-z][A-Za-z0-9.]*|R[A-Za-z0-9.]+)`), Confirm: line(`^(Package|Imports|Depends|LinkingTo|Suggests|Remotes)[ \t]*:`), Single: true, Note: "A package `DESCRIPTION` lists ranges. renv and packrat record a project library."},
	{ID: "julia", Name: "Julia Pkg", Languages: []string{"Julia"}, Manifests: []string{"Project.toml", "JuliaProject.toml"}, Locks: []Lock{{Path: "Manifest.toml", Expected: true, Generic: true}, {Path: "JuliaManifest.toml"}, {Path: "Manifest-v#.#.toml", Generic: true}, {Path: "JuliaManifest-v#.#.toml"}}, Support: Default, Format: TOML, Keys: []string{"deps"}, ConfirmKeys: []string{"deps", "compat", "extras", "targets", "weakdeps", "sources", "workspace", "extensions", "uuid"}, Confirm: line(`^\s*(\[["']?(deps|compat|extras|targets|weakdeps|sources|workspace|extensions)["']?\]|uuid\s*=)`)},

	// Functional languages
	{ID: "cabal", Name: "Cabal", Languages: []string{"Haskell"}, Manifests: []string{"*.cabal", "cabal.project"}, Locks: locks("cabal.project.freeze"), Support: OptIn, Format: Program, Declares: line(`^\s*build-depends\s*:[\s,]*[A-Za-z][A-Za-z0-9-]*\s*([,<>=^&|{]|$)`), Syntax: haskell, Unless: []string{"stack"}},
	{ID: "stack", Name: "Stack", Languages: []string{"Haskell"}, Manifests: []string{"stack.yaml"}, Locks: locks("stack.yaml.lock"), Support: Default, Format: YAML, Keys: []string{"extra-deps", "resolver=", "snapshot="}, Fields: []string{"git", "github", "gitlab", "bitbucket", "hg", "archive", "url"}, ConfirmKeys: []string{"resolver", "snapshot"}, Confirm: line(`^["']?(resolver|snapshot)["']?\s*:`), Single: true},
	{ID: "rebar", Name: "Rebar3", Languages: []string{"Erlang"}, Manifests: []string{"rebar.config"}, Locks: locks("rebar.lock"), Support: Default, Format: Program, Declares: line(`\{\s*deps\s*,\s*\[\s*(\{|[a-z])`), Syntax: erlang},
	{ID: "gleam", Name: "Gleam", Languages: []string{"Gleam"}, Manifests: []string{"gleam.toml"}, Locks: []Lock{{Path: "manifest.toml", Expected: true, Generic: true}}, Support: Default, Format: TOML, Keys: []string{"dependencies", "dev-dependencies", "dev_dependencies"}, Single: true},
	{ID: "opam", Name: "opam", Languages: []string{"OCaml", "Rocq"}, Manifests: []string{"*.opam", "opam"}, Locks: locks("{file}.locked"), Support: OptIn, Format: Program, Declares: line(`^\s*depends\s*:\s*[\[(\s]*"`), Syntax: opam, Confirm: line(`^opam-version\s*:`), PerFile: true, Single: true},
	{ID: "swipl", Name: "SWI-Prolog packs", Languages: []string{"Prolog"}, Manifests: []string{"pack.pl"}, Support: None, Format: Program, Declares: line(`^\s*requires\s*\(`), Syntax: prolog, Confirm: line(`^\s*(name|version|title)\s*\(`)},
	{ID: "elm", Name: "Elm", Languages: []string{"Elm"}, Manifests: []string{"elm.json"}, Support: None, Format: JSON, Keys: []string{"dependencies.direct", "dependencies.indirect", "dependencies"}, Note: "Applications list exact versions in `elm.json`."},
	{ID: "lake", Name: "Lake", Languages: []string{"Lean"}, Manifests: []string{"lakefile.toml", "lakefile.lean"}, Locks: locks("lake-manifest.json"), Support: Default, Format: TOML, Keys: []string{"require"}, Fields: []string{"name"}, Declares: line(`^\s*require\s+["«A-Za-z]`), Syntax: lean, Settings: []Setting{{Match: line(`^\s*(packagesDir|manifestFile)\b`)}}, Single: true},

	// Systems and general-purpose languages
	{ID: "zig", Name: "Zig", Languages: []string{"Zig"}, Manifests: []string{"build.zig.zon"}, Support: None, Format: Program, Declares: line(`\.dependencies\s*=\s*\.\{\s*\.`), Syntax: zig, Note: "The manifest records content hashes."},
	{ID: "nimble", Name: "Nimble and Atlas", Languages: []string{"Nim"}, Manifests: []string{"*.nimble"}, Locks: locks("nimble.lock", "atlas.lock"), Support: OptIn, Format: Program, Declares: line(`^\s*(taskRequires\s*\(?\s*"[^"\n]*"\s*,\s*"|requires\s*\(?\s*"(nim\b[^"\n]*"\s*,\s*")?([A-MO-Za-mo-z]|[Nn]([^"\nIi]|[Ii]([^"\nMm]|[Mm][A-Za-z0-9_]))))`), Syntax: nim, Single: true},
	{ID: "shards", Name: "Shards", Languages: []string{"Crystal"}, Manifests: []string{"shard.yml"}, Locks: locks("shard.lock"), Support: Default, Format: YAML, Keys: []string{"dependencies", "development_dependencies"}, Single: true},
	{ID: "dub", Name: "DUB", Languages: []string{"D"}, Manifests: []string{"dub.json", "dub.sdl"}, Locks: locks("dub.selections.json"), Support: Default, Format: JSON, Keys: []string{"dependencies"}, Open: true, Declares: line(`^\s*dependency\s+"`), Syntax: dlang},
	{ID: "haxelib", Name: "Haxelib and hmm", Languages: []string{"Haxe"}, Manifests: []string{"haxelib.json", "hmm.json"}, Support: None, Format: JSON, Keys: []string{"dependencies"}},
	{ID: "luarocks", Name: "LuaRocks", Languages: []string{"Lua"}, Manifests: []string{"*.rockspec"}, Locks: locks("luarocks.lock"), Support: OptIn, Format: Program, Declares: line(`^\s*(build_|test_)?dependencies\s*=\s*\{\s*(["']lua(\s[^"'\n]*|[<>=~][^"'\n]*)?["']\s*[,;]\s*)?["']([^l"']|l[^u"']|lu[^a"']|lua[^\s"'<>=~])`), Syntax: lua, Single: true},
	{ID: "cpan", Name: "CPAN with Carton or Carmel", Languages: []string{"Perl"}, Manifests: []string{"cpanfile"}, Locks: locks("cpanfile.snapshot"), Support: OptIn, Format: Program, Declares: line(`^\s*(requires|recommends|suggests|test_requires|build_requires|configure_requires|author_requires)\s*\(?\s*["']([^p"']|p[^e"']|pe[^r"']|per[^l"']|perl[^"'])`), Syntax: perl, Single: true},

	// Go before modules
	{ID: "dep", Name: "Go dep", Languages: []string{"Go"}, Manifests: []string{"Gopkg.toml"}, Locks: locks("Gopkg.lock"), Support: Default, Format: TOML, Keys: []string{"constraint", "override", "required"}, Fields: []string{"name"}, Open: true, Single: true},
	{ID: "glide", Name: "Glide", Languages: []string{"Go"}, Manifests: []string{"glide.yaml"}, Locks: locks("glide.lock"), Support: Default, Format: YAML, Keys: []string{"import", "testImport"}, Fields: []string{"package"}, Single: true},
	{ID: "godep", Name: "godep and govendor", Languages: []string{"Go"}, Manifests: []string{"Godeps/Godeps.json", "vendor/vendor.json"}, Support: None, Format: JSON, Keys: []string{"Deps", "package"}, Note: "The manifest records exact revisions."},

	// Games and robotics
	{ID: "unity", Name: "Unity Package Manager", Languages: []string{"C#"}, Manifests: []string{"Packages/manifest.json"}, Locks: locks("packages-lock.json"), Support: Default, Format: JSON, Keys: []string{"dependencies"}, Settings: []Setting{{Key: "enableLockFile"}}, Single: true},

	// WebAssembly, schemas and configuration languages
	{ID: "buf", Name: "Buf", Languages: []string{"Protocol Buffers"}, Manifests: []string{"buf.yaml"}, Locks: locks("buf.lock"), Support: OptIn, Format: YAML, Keys: []string{"deps"}},
	{ID: "jsonnet-bundler", Name: "Jsonnet Bundler", Languages: []string{"Jsonnet"}, Manifests: []string{"jsonnetfile.json"}, Locks: locks("jsonnetfile.lock.json"), Support: Default, Format: JSON, Keys: []string{"dependencies"}, Fields: []string{"source"}, Single: true},

	// Infrastructure and operations
	{ID: "terragrunt", Name: "Terragrunt", Languages: []string{"HCL"}, Manifests: []string{"terragrunt.hcl"}, Locks: locks(".terraform.lock.hcl"), Support: Default, Format: Program, Syntax: HCL, Single: true, Note: "Each unit keeps the lockfile of the Terraform module that it runs."},
	{ID: "helmfile", Name: "Helmfile", Languages: []string{"YAML"}, Manifests: []string{"helmfile.yaml", "helmfile.yml", "helmfile.yaml.gotmpl"}, Locks: locks("helmfile.lock"), Support: OptIn, Format: YAML, Templated: true, Open: true, Declared: helmfileCharts, Settings: []Setting{{Key: "lockFilePath"}}, Single: true, Note: "Only releases that name a chart of a declared repository are locked. A release inside a template condition or loop, or in another file, leaves the answer open."},
	{ID: "vendir", Name: "vendir", Languages: []string{"YAML"}, Manifests: []string{"vendir.yml"}, Locks: locks("vendir.lock.yml"), Support: Default, Format: YAML, Keys: []string{"directories"}, Fields: []string{"contents"}, Single: true},
	{ID: "devbox", Name: "Devbox", Languages: []string{"Nix"}, Manifests: []string{"devbox.json"}, Locks: locks("devbox.lock"), Support: Default, Format: JSONC, Keys: []string{"packages"}, Single: true},
	{ID: "mise", Name: "mise", Languages: []string{"Any"}, Manifests: []string{"mise.toml", ".mise.toml", "mise/config.toml", ".mise/config.toml"}, Locks: locks("mise.lock"), Support: OptIn, Format: TOML, Keys: []string{"tools"}, Open: true, Note: "Tool versions, not libraries."},
	{ID: "apm", Name: "Agent Package Manager", Languages: []string{"Any"}, Manifests: []string{"apm.yml"}, Locks: locks("apm.lock.yaml"), Support: Default, Format: YAML, Keys: []string{"dependencies.*"}, Fields: []string{"git", "name", "path", "id"}, ConfirmKeys: []string{"dependencies"}, Confirm: line(`^["']?dependencies["']?\s*:`), Single: true},
	{ID: "ansible", Name: "Ansible Galaxy", Languages: []string{"YAML"}, Manifests: []string{"requirements.yml", "galaxy.yml"}, Support: None, Format: YAML, Keys: []string{"collections", "roles", "dependencies"}, ConfirmKeys: []string{"collections", "roles", "namespace"}, ConfirmItems: []string{"src", "name", "include"}, Confirm: line(`^["']?(collections|roles|namespace)["']?\s*:|^-\s+["']?(src|name|include)["']?\s*:`)},
	{ID: "puppet", Name: "Puppet r10k and librarian-puppet", Languages: []string{"Puppet"}, Manifests: []string{"Puppetfile"}, Locks: locks("Puppetfile.lock"), Support: OptIn, Format: Program, Declares: line(`^\s*mod\s+["']`), Syntax: Ruby, Single: true, Note: "Only librarian-puppet writes a lockfile."},
}

// pixiKeys lists the dependency tables of a workspace, its features and the
// platforms of both.
func pixiKeys() []string {
	var keys []string
	for _, scope := range []string{"", "target.*.", "feature.*.", "feature.*.target.*."} {
		for _, table := range []string{"dependencies", "pypi-dependencies", "build-dependencies", "host-dependencies"} {
			keys = append(keys, scope+table)
		}
	}
	// A package that Pixi builds has tables of its own.
	for _, table := range []string{"build-dependencies", "host-dependencies", "run-dependencies"} {
		keys = append(keys, "package."+table, "package.target.*."+table)
	}
	return keys
}
