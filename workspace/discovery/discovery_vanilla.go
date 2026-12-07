package discovery

// discoverVanilla recognizes Mojang server jars. A Fabric meta launcher also
// embeds version.json; it is rejected here because the loader installation
// owns that artifact, not plain Minecraft.
func discoverVanilla(s *scan) ([]Installation, []Finding) {
	return discoverProductCandidates(s, inspectVanillaInstallation)
}

func inspectVanillaInstallation(
	s *scan,
	primary *artifact,
) ([]Installation, error) {
	launchProperties, err := readProductProperties(
		s,
		primary,
		fabricLaunchPropertiesPath,
	)
	if err != nil {
		return nil, err
	}
	if fabricLauncherPropertiesAreServer(launchProperties) {
		return nil, nil
	}

	versionJSON, ok, err := readProductEntry(
		s,
		primary,
		mojangVersionJSONEntry,
	)
	if err != nil || !ok {
		return nil, err
	}
	spec, err := readVersionJSON(versionJSON)
	if err != nil {
		return nil, err
	}
	if spec.installer {
		return nil, nil
	}

	identity := NewVanillaIdentity(spec.version())
	installation := NewInstallation(identity, primary.Path())
	return []Installation{installation}, nil
}
