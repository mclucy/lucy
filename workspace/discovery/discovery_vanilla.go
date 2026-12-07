package discovery

// discoverVanilla recognizes Mojang server jars. A Fabric meta launcher also
// embeds version.json; it is rejected here because the loader installation
// owns that artifact, not plain Minecraft.
func discoverVanilla(s *scan) ([]Installation, []Finding) {
	return discoverProductCandidates(s, inspectVanillaInstallation)
}

func inspectVanillaInstallation(p *probe) []Installation {
	if fabricLauncherPropertiesAreServer(p.properties(fabricLaunchPropertiesPath)) {
		return nil
	}
	data, ok := p.entry(mojangVersionJSONEntry)
	if !ok {
		return nil
	}
	spec, err := readVersionJSON(data)
	if err != nil {
		p.fail(err)
		return nil
	}
	if spec.installer {
		return nil
	}
	return []Installation{
		NewInstallation(NewVanillaIdentity(spec.version()), p.primary.Path()),
	}
}
