# Weather illustrations

Original artwork for the weather surfaces, drawn by `build.py` in this folder.
Each condition has a `-dark` master for dark grounds and a `-light` one for
light grounds. Masters are 384 px, larger than any size the shell draws, so the
renderer only scales down.

Regenerate with `python3 build.py`. The names are the ones `WeatherIconName`
returns, so a condition added there needs a drawing here.
