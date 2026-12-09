/*
 * printargs prints the command line it was started with, as the ANSI
 * GetCommandLineA returns it, and every argument its C runtime parsed
 * from that line, one per line. args_windows_test.go compiles it with
 * gcc and runs it with a script check's values (backlog 3.135).
 */
#include <stdio.h>
#include <windows.h>

int main(int argc, char **argv) {
	int i;

	printf("cmdline=[%s]\n", GetCommandLineA());
	printf("argc=%d\n", argc);
	for (i = 1; i < argc; i++) {
		printf("argv=[%s]\n", argv[i]);
	}
	return 0;
}
