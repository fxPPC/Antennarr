# Exercise the maintenance workflow using the same checks as the main series.
require 'open3'
require 'yaml'

def jobs(file)
  path = File.expand_path("../.github/workflows/#{file}.yml", __dir__)
  YAML.safe_load(File.read(path), aliases: true).fetch('jobs')
end

source = jobs('source-checks')
gate = source.fetch('test')
abort 'Required status check renamed' unless gate.fetch('name') == 'Source and media tests'
abort 'Both Linux architectures must run' unless source.dig('native', 'strategy', 'matrix', 'runner').sort ==
  %w[ubuntu-24.04 ubuntu-24.04-arm]
abort 'Missing native checks' unless gate.fetch('needs') == 'native' && gate.fetch('if') == 'always()'
step = gate.fetch('steps').last
abort 'Missing native result' unless step.dig('env', 'RESULT') == '${{ needs.native.result }}'
%w[success skipped failure cancelled].each do |result|
  output, status = Open3.capture2e({'RESULT' => result}, 'bash', '-e', '-c', step.fetch('run'))
  abort "Unexpected gate result for #{result}: #{output}" unless status.success? == (result == 'success')
end

release = jobs('release')
publish = release.fetch('publish')
abort 'Missing release approval' unless publish.fetch('environment') == 'release'
%w[preflight verify-source candidate native-apps].each do |job|
  abort "Missing publication gate for #{job}" unless publish.fetch('needs').include?(job) &&
    publish.fetch('if').include?("needs.#{job}.result == 'success'")
end

# Maintenance never changes the current series, even if a dispatch input changes.
commands = publish.fetch('steps').map { |s| s['run'] }.compact.join("\n")
abort 'GitHub Latest must stay on the current series' unless
  commands.lines.grep(/gh release edit/).map(&:strip) == ['gh release edit "$VERSION" --draft=false --latest=false']
abort 'Only the patch and 1.2 Docker tags may be published' unless
  commands.scan(/imagetools create --tag "([^"]+)"/).flatten.sort == %w[$IMAGE:$MINOR_TAG $IMAGE:$VERSION] &&
  commands.include?('test "$MINOR_TAG" = 1.2') && !commands.include?('sync-docker-latest')
puts 'Passed Linux, approval, and maintenance tag checks.'

desktop = jobs('native-downloads')
%w[macos windows].each do |platform|
  matrix = desktop.fetch("smoke-#{platform}").dig('strategy', 'matrix', 'include')
  %w[amd64 arm64].each do |arch|
    target = "#{platform}-#{arch}"
    baselines = matrix.select { |row| row['target'] == target }.map { |row| row['baseline'] }.compact
    abort "Missing v1.2.3 upgrade on #{target}" unless baselines.include?('v1.2.3')
    abort "Unexpected upgrade from a later series on #{target}" if baselines.any? { |v| !v.match?(/^v1\.[12]\./) }
  end
end
puts 'Passed desktop upgrade coverage checks.'
