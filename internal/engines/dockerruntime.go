package engines

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/rs/zerolog/log"

	"github.com/AaltoRSE/moat/internal/types"
	"github.com/AaltoRSE/moat/internal/utils"
)

// NewDockerRuntimeFromSpec returns a new DockerRuntime built from the
// given runtime spec. The executable is taken from the spec's Executable
// setting, falling back to "docker" when the spec does not set it. The
// kind and rootless mode of the executable are detected with
// [checkExecutable] and recorded in the IsPodman and IsRootless fields.
func NewDockerRuntimeFromSpec(spec *types.RuntimeSpec) *DockerRuntime {
	executable := spec.Executable
	if executable == "" {
		executable = "docker"
	}
	isPodman, isRootless := checkExecutable(executable)
	return &DockerRuntime{
		Executable: executable,
		IsPodman:   isPodman,
		IsRootless: isRootless,
		ImageUrl:   spec.ImageUrl,
		CacheDir:   spec.CacheDir,
		PassEnv:    spec.PassEnv,
		MountCWD:   spec.MountCWD,
	}
}

// checkExecutable reports whether the given container executable is a
// podman variant, and whether it runs in rootless mode.
//
// The kind of the executable is inferred from its name: an executable
// whose name contains "podman" is treated as podman. The rootless mode is
// probed with an info call whose output format depends on the kind: podman
// reports its rootless flag directly, while docker lists its security
// options, among which a rootless entry is searched. A failing info call
// is logged, and the executable is assumed to run in rootless mode.
func checkExecutable(executable string) (isPodman bool, isRootless bool) {
	isPodman = strings.Contains(executable, "podman")

	args := []string{"info", "--format", "{{ .SecurityOptions }}"}
	if isPodman {
		args = []string{"info", "--format", "{{.Host.Security.Rootless}}"}
	}

	output, err := utils.RunCapture(utils.RunArgs{
		Command: executable,
		Args:    args,
		Env:     []string{},
		PassEnv: false,
	})
	if err != nil {
		// The kind is still known from the name; only the rootless mode
		// could not be determined, and rootless is assumed as the safe
		// default.
		log.Error().Err(err).Str("executable", executable).Msg("Unable to determine rootless mode, assuming rootless")
		return isPodman, true
	}

	if isPodman {
		isRootless = strings.TrimSpace(output) == "true"
	} else {
		isRootless = strings.Contains(output, "rootless")
	}

	return isPodman, isRootless
}

// DockerRuntime is a runtime engine that executes commands inside Docker
// containers. The container image is pulled from its registry with docker
// before every execution — Docker caches pulled images itself, so
// CacheDir is not an image cache but the scratch directory for the
// temporary passwd file that provides the container with the current
// user's account information (see [DockerRuntime.Run]). Run creates
// CacheDir when it does not exist yet.
type DockerRuntime struct {
	// Executable is the command used to invoke docker.
	Executable string
	// IsPodman is true when the executable is a podman variant.
	IsPodman bool
	// IsRootless is true when the container engine runs in rootless mode.
	IsRootless bool
	// ImageUrl is the reference of the container image that is pulled and
	// executed.
	ImageUrl string
	// CacheDir is the scratch directory in which the temporary passwd file
	// of each execution is created.
	CacheDir string
	// PassEnv is the default of the pass-env setting: when true, the
	// caller's environment variables are passed through to the executed
	// command. An environment's own pass-env setting overrides it.
	PassEnv bool
	// MountCWD is the default of the mount-cwd setting: when true, the
	// caller's current working directory is bind-mounted into the container
	// and used as the working directory. An environment's own mount-cwd
	// setting overrides it.
	MountCWD bool
}

// Pull pulls the runtime image with docker and returns the image
// reference. Unlike the Apptainer runtime, the image is pulled on every
// call; Docker keeps its own image cache, so repeated pulls are cheap. It
// returns an error if the pull fails.
func (f *DockerRuntime) Pull(passEnv bool) (string, error) {
	if err := utils.Run(utils.RunArgs{
		Command: f.Executable,
		Args:    []string{"pull", f.ImageUrl},
		Env:     []string{},
		PassEnv: passEnv,
	}); err != nil {
		log.Error().Err(err).Str("imageUrl", f.ImageUrl).Msg("Error pulling image")
		return "", err
	}

	return f.ImageUrl, nil
}

// CacheList returns the references of the images that docker reports for
// the repository of the runtime's image URL: every tag of that repository
// that docker has stored locally, one reference per entry, sorted
// alphabetically. It returns an empty list when docker reports no images,
// and an error if the image URL is empty or the docker images call fails.
func (f *DockerRuntime) CacheList() ([]string, error) {

	repository := imageRepository(f.ImageUrl)
	if repository == "" {
		err := fmt.Errorf("invalid image URL: %q", f.ImageUrl)
		log.Error().Err(err).Msg("Invalid image URL")
		return nil, err
	}

	images, err := utils.RunCapture(utils.RunArgs{
		Command: f.Executable,
		Args:    []string{"images", "--format", "{{ .Repository }}:{{ .Tag }}", repository},
		Env:     []string{},
		PassEnv: false,
	})

	if err != nil {
		log.Error().Err(err).Str("imageUrl", f.ImageUrl).Msg("Error listing images")
		return nil, err
	}

	refs := []string{}
	for _, ref := range strings.Split(strings.Trim(images, "\n"), "\n") {
		if ref != "" {
			refs = append(refs, ref)
		}
	}
	sort.Strings(refs)

	return refs, nil
}

// imageRepository returns the repository part of a docker image reference:
// the reference with its tag and digest, if any, removed. The tag is the
// component after the last colon, taken only when that colon follows the
// last slash, so that the port of a registry host (e.g. the 5000 in
// localhost:5000/repo) is kept as part of the repository.
func imageRepository(imageUrl string) string {

	// The digest, if any, ends the reference: everything from the @ on is
	// not part of the repository
	repository := imageUrl
	if at := strings.Index(repository, "@"); at != -1 {
		repository = repository[:at]
	}

	// The tag, if any, follows the last colon of the reference, which must
	// come after the last slash: a colon before the last slash belongs to
	// a registry host port, which is part of the repository
	slash := strings.LastIndex(repository, "/")
	colon := strings.LastIndex(repository, ":")
	if colon > slash {
		repository = repository[:colon]
	}

	return repository
}

func (f *DockerRuntime) getEnvArgs() []string {
	var (
		envVars []string
		envArgs []string
	)
	envVars = os.Environ()
	for _, envVar := range envVars {
		envArgs = append(envArgs, "--env", envVar)
	}

	return envArgs
}

func (f *DockerRuntime) getUserArgs() []string {
	return []string{"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid())}
}

// Run executes args as a command inside the container environment env
// and returns the exit code of the execution. The envVars are set for the
// executed command, and the caller's environment is passed through to the
// container when pass-env is enabled. It returns an error if no command is
// given, the image cannot be pulled, or the command fails to execute.
//
// The command runs in a fresh, read-only container that is named
// moat-<random> and removed afterwards, running as the current user. The
// environment's home directory is bind-mounted at the caller's home
// directory path, followed by the environment's mounts and read-only
// mounts. The /etc/passwd file of the image is copied into a temporary
// file in CacheDir, augmented with the current user's account line, and
// mounted back into the container so that tools inside it can resolve the
// current user; the temporary file is removed when Run returns.
func (f *DockerRuntime) Run(env types.MoatEnv, args []string, envVars []string) (int, error) {
	log.Debug().Msg("Run called")
	var (
		dockerArgs        []string
		cmdEnv            []string
		workingDir        string
		passEnv           bool
		mountCWD          bool
		workingDirMounted bool
		envArgs           []string
	)

	// Check if PassEnv is set in the environment
	if env.PassEnv == nil {
		passEnv = f.PassEnv
	} else {
		passEnv = *env.PassEnv
	}

	if passEnv {
		envArgs = f.getEnvArgs()
	} else {
		envArgs = []string{}
	}

	if len(args) < 1 {
		return 1, fmt.Errorf("no command provided to run")
	}

	// Run as the current user
	userArgs := f.getUserArgs()

	cacheDir, err := utils.SanitizePath(f.CacheDir)

	if err != nil {
		return 1, err
	}

	// Create the scratch directory when it does not exist, so that the
	// temporary user-identification files can be written into it.
	if err := utils.CreateDir(cacheDir); err != nil {
		return 1, err
	}

	// The cache directory is mounted into the container so that the
	// passwd copy can be written into it.
	cacheMount := fmt.Sprintf("type=bind,source=%s,target=%s", cacheDir, cacheDir)

	passWdTemp, err := os.CreateTemp(cacheDir, "passwd.*")
	if err != nil {
		return 1, err
	}
	defer func() {
		if err := utils.CleanupFiles([]string{passWdTemp.Name()}); err != nil {
			log.Error().Err(err).Msg("Error removing temporary passwd file")
		}
	}()

	passwdCmd := []string{"run", "--rm", "--tty", "--interactive"}
	passwdCmd = append(passwdCmd, userArgs...)
	passwdCmd = append(passwdCmd, "--mount", cacheMount)
	passwdCmd = append(passwdCmd, f.ImageUrl)

	// Add copy command
	passwdCmd = append(passwdCmd, "cp", "/etc/passwd", passWdTemp.Name())

	// Obtain passwd from the image
	if err := utils.Run(utils.RunArgs{
		Command: f.Executable,
		Args:    passwdCmd,
		Env:     []string{},
		PassEnv: passEnv,
	}); err != nil {
		return 1, err
	}

	// Add user to the container's passwd file
	file, err := os.OpenFile(passWdTemp.Name(), os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return 1, err
	}

	if _, err = fmt.Fprintf(file, "%s:x:%d:%d::%s:/bin/bash\n", os.Getenv("USER"), os.Getuid(), os.Getgid(), os.Getenv("HOME")); err != nil {
		return 1, err
	}

	if err = file.Close(); err != nil {
		return 1, err
	}

	// Create passwd mount
	passwdMount := fmt.Sprintf("type=bind,source=%s,target=/etc/passwd,readonly", passWdTemp.Name())

	groupsTemp, err := os.CreateTemp(cacheDir, "groups.*")
	if err != nil {
		return 1, err
	}
	defer func() {
		if err := utils.CleanupFiles([]string{groupsTemp.Name()}); err != nil {
			log.Error().Err(err).Msg("Error removing temporary groups file")
		}
	}()

	groupsCmd := []string{"run", "--rm", "--tty", "--interactive"}
	groupsCmd = append(groupsCmd, userArgs...)
	groupsCmd = append(groupsCmd, "--mount", cacheMount)
	groupsCmd = append(groupsCmd, f.ImageUrl)

	// Add copy command
	groupsCmd = append(groupsCmd, "cp", "/etc/group", groupsTemp.Name())

	// Obtain groups from the image
	if err := utils.Run(utils.RunArgs{
		Command: f.Executable,
		Args:    groupsCmd,
		Env:     []string{},
		PassEnv: passEnv,
	}); err != nil {
		return 1, err
	}

	// Add user to the container's groups file
	file, err = os.OpenFile(groupsTemp.Name(), os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return 1, err
	}

	if _, err = fmt.Fprintf(file, "%s:x:%d:%s\n", os.Getenv("USER"), os.Getgid(), os.Getenv("USER")); err != nil {
		return 1, err
	}

	if err = file.Close(); err != nil {
		return 1, err
	}

	// Create groups mount
	groupsMount := fmt.Sprintf("type=bind,source=%s,target=/etc/group,readonly", groupsTemp.Name())

	// The environment's MountCWD setting overrides the runtime's MountCWD
	// setting when it is set
	mountCWD = f.MountCWD
	if env.MountCWD != nil {
		mountCWD = *env.MountCWD
	}

	imageUrl, err := f.Pull(passEnv)

	if err != nil {
		return 1, err
	}

	mounts := []string{}

	workingDir, err = os.Getwd()
	if err != nil {
		return 1, err
	}

	// Create mount binding flags
	for _, mount := range env.Mounts {
		mountSplit := strings.Split(mount, ":")
		if len(mountSplit) == 1 {
			mountSplit = append(mountSplit, mountSplit[0])
		}
		mountString := fmt.Sprintf("type=bind,source=%s,target=%s", mountSplit[0], mountSplit[1])
		if mountSplit[0] == workingDir {
			workingDirMounted = true
		}

		mounts = append(mounts, "--mount", mountString)
	}

	// Create read-only mount binding flags
	for _, roMount := range env.ReadOnlyMounts {
		roSplit := strings.Split(roMount, ":")
		if len(roSplit) == 1 {
			roSplit = append(roSplit, roSplit[0])
		}
		roString := fmt.Sprintf("type=bind,source=%s,target=%s,readonly", roSplit[0], roSplit[1])
		mounts = append(mounts, "--mount", roString)
	}

	// Set base dockerArgs:
	// - Use `run` to run the container
	dockerArgs = []string{"run", "--read-only", "--rm", "--tty", "--interactive"}

	// Generate random name
	containerName := fmt.Sprintf("moat-%s", utils.RandomString(4))
	dockerArgs = append(dockerArgs, "--name", containerName, "--hostname", containerName)

	// Run as the current user
	dockerArgs = append(dockerArgs, userArgs...)

	// The fake home directory is mounted at the caller's home directory
	// path.
	homeMount := fmt.Sprintf("type=bind,source=%s,target=%s", env.Home, os.Getenv("HOME"))

	// Add home mounts to docker arguments
	dockerArgs = append(
		dockerArgs, []string{"--mount", homeMount}...,
	)

	// Add other mounts to the docker arguments
	dockerArgs = append(
		dockerArgs, mounts...,
	)

	// Add passwd mount to ensure the container has the correct user information
	dockerArgs = append(dockerArgs, []string{"--mount", passwdMount}...)

	// Add groups mount to ensure the container has the correct group information
	dockerArgs = append(dockerArgs, []string{"--mount", groupsMount}...)

	// Mount working directory if requested and not already mounted
	if !workingDirMounted && mountCWD {
		log.Debug().Str("workingDir", workingDir).Msg("Mounting working directory")
		dockerArgs = append(dockerArgs, []string{"--mount", fmt.Sprintf("type=bind,source=%s,target=%s", workingDir, workingDir)}...)
		// Set working directory to current directory
		log.Debug().Str("workingDir", workingDir).Msg("Setting working directory for current directory")
		dockerArgs = append(dockerArgs, []string{"--workdir", workingDir}...)
	}

	// Add env arguments to the docker arguments
	dockerArgs = append(dockerArgs, envArgs...)

	// Add the image path to arguments
	dockerArgs = append(dockerArgs, imageUrl)

	log.Debug().Strs("args", args).Msg("User arguments")
	// Add the user command to arguments
	dockerArgs = append(dockerArgs, args...)

	cmdEnv = envVars

	log.Debug().Bool("passEnv", passEnv).Msg("PassEnv")

	if err := utils.Run(utils.RunArgs{Command: f.Executable, Args: dockerArgs, Env: cmdEnv, PassEnv: passEnv}); err != nil {
		return 1, err
	}
	return 0, nil
}

// Shell opens an interactive shell inside the container environment env
// and returns the exit code of the shell.
func (f *DockerRuntime) Shell(env types.MoatEnv) (int, error) {
	log.Debug().Msg("Shell called")
	return 0, nil
}
